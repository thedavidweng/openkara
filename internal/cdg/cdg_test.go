package cdg

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func ptrString(v string) *string { return &v }

func packet(instruction byte, data [16]byte) Packet {
	return Packet{Command: CommandCDG, Instruction: instruction, Data: data}
}

func TestParsePacketsIgnoresTrailingBytes(t *testing.T) {
	raw := make([]byte, 34)
	raw[0] = CommandCDG
	raw[1] = 1
	raw[4] = 5
	packets := ParseBytes(raw)
	if len(packets) != 1 {
		t.Fatalf("expected one packet, got %d", len(packets))
	}
	if !packets[0].IsCDG() || packets[0].Data[0] != 5 {
		t.Fatalf("unexpected packet: %+v", packets[0])
	}
}

func TestRendererMemoryPresetTileAndTransparent(t *testing.T) {
	r := NewRenderer()
	var colors [16]byte
	// Palette color 1: pure white; color 2: pure red.
	colors[2], colors[3] = 0x3f, 0xff
	colors[4], colors[5] = 0x3c, 0x00
	if !r.ProcessPacket(packet(cmdColorsLow, colors)) {
		t.Fatal("palette load should change state")
	}
	r.ProcessPacket(packet(cmdMemoryPreset, [16]byte{}))

	var tile [16]byte
	tile[1] = 1 // color1 white
	tile[2] = 1 // row 1 => y 12, first visible row
	tile[3] = 1 // column 1 => x 6, first visible column
	tile[4] = 0x3f
	if !r.ProcessPacket(packet(cmdTileBlock, tile)) {
		t.Fatal("tile should change framebuffer")
	}
	visible := r.ToVisibleRGBA()
	if len(visible) != VisibleRGBALen {
		t.Fatalf("visible length %d, want %d", len(visible), VisibleRGBALen)
	}
	if got := visible[0:4]; got[0] != 255 || got[1] != 255 || got[2] != 255 || got[3] != 255 {
		t.Fatalf("first visible pixel = %v, want white", got)
	}
	var transparent [16]byte
	r.ProcessPacket(packet(cmdDefineTransparent, transparent))
	if got := r.ToVisibleRGBA()[27]; got != 0 {
		t.Fatalf("transparent alpha = %d, want 0", got)
	}
}

func TestRendererXORAndScrollDoNotCorruptFrame(t *testing.T) {
	r := NewRenderer()
	var tile [16]byte
	tile[2], tile[3] = 1, 1
	tile[4] = 0x3f
	tile[1] = 1
	if !r.ProcessPacket(packet(cmdTileBlockXOR, tile)) {
		t.Fatal("xor nonzero should change framebuffer")
	}
	var scroll [16]byte
	scroll[1] = 0x20 // left copy
	r.ProcessPacket(packet(cmdScrollCopy, scroll))
	if len(r.ToVisibleRGBA()) != VisibleRGBALen {
		t.Fatal("scroll corrupted framebuffer dimensions")
	}
}

func TestRendererSnapshotRestoreRoundTrip(t *testing.T) {
	r := NewRenderer()
	var preset [16]byte
	preset[0] = 5
	r.ProcessPacket(packet(cmdMemoryPreset, preset))
	snapshot := r.Snapshot()
	before := r.ToVisibleRGBA()
	r.Reset()
	r.Restore(snapshot)
	after := r.ToVisibleRGBA()
	if string(before) != string(after) {
		t.Fatal("restore did not reproduce framebuffer")
	}
}

func TestServiceSeekableFrameVersionsAndInvalidation(t *testing.T) {
	service := NewService()
	packets := make([]Packet, 900)
	var preset [16]byte
	preset[0] = 3
	packets[0] = packet(cmdMemoryPreset, preset)
	packets[450] = packet(cmdDefineTransparent, [16]byte{3})
	service.LoadPackets("song", packets, 7)

	service.ObservePlayback(model.PlaybackPositionEvent{MS: 4, TransportGeneration: 7, Snapshot: model.PlaybackSnapshot{SongID: ptrString("song"), TransportGeneration: 7}})
	frame, err := service.Frame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if frame.Width != VisibleWidth || frame.Height != VisibleHeight || len(frame.RGBA) != VisibleRGBALen {
		t.Fatalf("bad frame shape %dx%d len=%d", frame.Width, frame.Height, len(frame.RGBA))
	}
	version := frame.FrameVersion

	service.ObservePlayback(model.PlaybackPositionEvent{MS: 1600, TransportGeneration: 7, Snapshot: model.PlaybackSnapshot{SongID: ptrString("song"), TransportGeneration: 7}})
	frame, _ = service.Frame(context.Background())
	if frame.FrameVersion <= version {
		t.Fatalf("transparent packet did not advance frame version: %d -> %d", version, frame.FrameVersion)
	}
	if frame.PacketIndex != 480 {
		t.Fatalf("packet index = %d, want 480", frame.PacketIndex)
	}
	if len(frame.RGBA) != VisibleRGBALen || frame.RGBA[3] != 0 {
		t.Fatal("expected transparent frame after packet 450")
	}

	status, _ := service.Status(context.Background())
	if status.Availability != CdgReady || status.PacketCount == nil || *status.PacketCount != 900 {
		t.Fatalf("unexpected status %+v", status)
	}
	if err := service.InvalidateDeletedSongs(context.Background(), []string{"song"}); err != nil {
		t.Fatal(err)
	}
	status, _ = service.Status(context.Background())
	if status.Availability != CdgNone {
		t.Fatalf("invalidated availability = %s", status.Availability)
	}
}

func TestZipExtraction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "song.zip")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	member, err := zw.Create("song.cdg")
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, PacketSize)
	raw[0], raw[1] = CommandCDG, 1
	if _, err := member.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	packets, err := ParseFileOrZip(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != 1 || !packets[0].IsCDGCommand() {
		t.Fatalf("unexpected zip packets %+v", packets)
	}
}

func TestParseFileOrZipRejectsOversizedLocalGraphics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "song.cdg")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(MaxGraphicsBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = ParseFileOrZip(context.Background(), path)
	if !errors.Is(err, ErrGraphicsTooLarge) {
		t.Fatalf("oversized local graphics error %v", err)
	}
}

func TestExtractCDGZipRejectsOversizedMember(t *testing.T) {
	var zipBytes bytes.Buffer
	zw := zip.NewWriter(&zipBytes)
	member, err := zw.Create("song.cdg")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for written := int64(0); written < MaxGraphicsBytes+1; written += int64(len(chunk)) {
		if _, err := member.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = ExtractCDGZipReader(bytes.NewReader(zipBytes.Bytes()), int64(zipBytes.Len()))
	if !errors.Is(err, ErrGraphicsTooLarge) {
		t.Fatalf("oversized zip member error %v", err)
	}
}
