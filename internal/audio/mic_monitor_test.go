package audio

import (
	"errors"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

type closerFunc func()

func (f closerFunc) Close() error {
	f()
	return nil
}

// fakeStreams replaces the audio devices and counts how often they open.
type fakeStreams struct {
	outputs, inputs         int
	outputsOpen, inputsOpen int
	render, capture         func([]float32)
}

func (f *fakeStreams) monitor(t *testing.T) *MicMonitor {
	t.Helper()
	monitor := NewMicMonitor()
	t.Cleanup(monitor.Close)
	monitor.SetReverb(0)
	monitor.SetPopFilter(false)
	monitor.openOutput = func(render func([]float32), _ bool) (micOutputHandle, error) {
		f.outputs++
		f.outputsOpen++
		f.render = render
		return closerFunc(func() { f.outputsOpen-- }), nil
	}
	monitor.openInput = func(_ string, _ bool, push func([]float32)) (micInputHandle, int, string, error) {
		f.inputs++
		f.inputsOpen++
		f.capture = push
		return closerFunc(func() { f.inputsOpen-- }), 48000, "Microphone", nil
	}
	return monitor
}

// heard returns the output's last sample after every singer sent 40 ms.
func (f *fakeStreams) heard(feed func([]float32)) float32 {
	output := make([]float32, 256*2)
	f.render(output)
	feed(constantSamples(0.1, 1920))
	clear(output)
	f.render(output)
	return output[len(output)-1]
}

func openPhones(t *testing.T, monitor *MicMonitor, count int) []*PhoneVoice {
	t.Helper()
	voices := make([]*PhoneVoice, count)
	for i := range voices {
		voice, err := monitor.OpenPhone(48000)
		if err != nil {
			t.Fatal(err)
		}
		voices[i] = voice
	}
	return voices
}

func TestPhonesSingTogether(t *testing.T) {
	streams := &fakeStreams{}
	monitor := streams.monitor(t)
	voices := openPhones(t, monitor, MaxPhoneVoices)
	if _, err := monitor.OpenPhone(48000); !errors.Is(err, errPhoneVoicesTaken) {
		t.Fatalf("one phone too many: %v", err)
	}
	level := streams.heard(func(samples []float32) {
		for _, voice := range voices {
			voice.Feed(samples)
		}
	})
	if abs32(level-0.1*MaxPhoneVoices) > 0.01 {
		t.Fatalf("%d phones at 0.1 sound like %v", MaxPhoneVoices, level)
	}
	voices[1].Close()
	if replacement := openPhones(t, monitor, 1)[0]; !replacement.Feed(constantSamples(0, 1)) || voices[1].Feed(constantSamples(0, 1)) {
		t.Fatal("the free microphone did not go to the next phone")
	}
	if streams.outputs != 1 {
		t.Fatalf("the output opened %d times while phones came and went", streams.outputs)
	}
}

func TestPhonesDoNotReplaceTheComputersMicrophone(t *testing.T) {
	streams := &fakeStreams{}
	monitor := streams.monitor(t)
	monitor.enabled = true
	if err := monitor.openStreamsLocked(); err != nil {
		t.Fatal(err)
	}
	phone := openPhones(t, monitor, 1)[0]
	level := streams.heard(func(samples []float32) {
		phone.Feed(samples)
		streams.capture(samples)
	})
	if abs32(level-0.2) > 0.01 {
		t.Fatalf("phone and computer at 0.1 sound like %v", level)
	}
	phone.Close()
	if state := monitor.State(); !state.Enabled || !state.Running || streams.inputs != 1 || streams.inputsOpen != 1 || streams.outputs != 1 {
		t.Fatalf("the computer's microphone did not keep running: %+v %+v", state, streams)
	}
}

func TestTurningMicrophonesOffStopsPhones(t *testing.T) {
	streams := &fakeStreams{}
	monitor := streams.monitor(t)
	phone := openPhones(t, monitor, 1)[0]
	if state := monitor.State(); !state.Enabled || !state.Running || streams.inputs != 0 {
		t.Fatalf("a phone alone: %+v %+v", state, streams)
	}
	var state model.MicrophoneState
	state, _ = monitor.SetEnabled(t.Context(), false)
	if state.Enabled || state.Running || streams.outputsOpen != 0 || phone.Feed(constantSamples(0, 1)) {
		t.Fatalf("the phone still sings: %+v %+v", state, streams)
	}
}

func TestTheLastPhoneClosesTheOutput(t *testing.T) {
	streams := &fakeStreams{}
	monitor := streams.monitor(t)
	for _, voice := range openPhones(t, monitor, 2) {
		if streams.outputsOpen != 1 {
			t.Fatal("the output closed while a phone was singing")
		}
		voice.Close()
	}
	if streams.outputsOpen != 0 || monitor.State().Enabled {
		t.Fatal("the output stayed open")
	}
}
