package align

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
)

// Engine runs the models. It is the separation engine.
type Engine interface {
	EnsureEngine(ctx context.Context) error
	OpenSequence(ctx context.Context, path string) (Session, error)
	// Vocals returns the separated vocals of a song, or the song itself.
	Vocals(ctx context.Context, songID string) (audio.PCM, error)
	Download(ctx context.Context, url string, size uint64, sha256, dir string, progress func(done uint64, total *uint64)) (string, error)
}

type Lyrics interface {
	Lyrics(ctx context.Context, songID string) (model.LyricsDocument, error)
	StoreAligned(ctx context.Context, base model.LyricsDocument, lines []model.LyricLine) error
}

type Options struct {
	ModelsDir string
	Engine    Engine
	Lyrics    Lyrics
	Romanizer Romanizer
	Languages func(ctx context.Context, songID string) ([]string, error)
}

type Phase string

const (
	PhaseIdle        Phase = ""
	PhaseDownloading Phase = "downloading"
	PhaseAligning    Phase = "aligning"
)

// Status is the work in progress. Total is 0 until it is known.
type Status struct {
	SongID      string
	Phase       Phase
	Done, Total uint64
}

type Plan struct {
	Available bool
	Download  uint64
}

var ErrBusy = errors.New("word timing is running for another song")

type Service struct {
	opts   Options
	mu     sync.Mutex
	cancel context.CancelFunc
}

func NewService(opts Options) *Service { return &Service{opts: opts} }

func (s *Service) path(m *Model) string { return filepath.Join(s.opts.ModelsDir, m.ID+".onnx") }

func (s *Service) installed(m *Model) bool {
	info, err := os.Stat(s.path(m))
	return err == nil && uint64(info.Size()) == m.Size
}

func (s *Service) prepare(ctx context.Context, songID string) (model.LyricsDocument, []Line, []string, error) {
	doc, err := s.opts.Lyrics.Lyrics(ctx, songID)
	if err != nil {
		return doc, nil, nil, err
	}
	if doc.Timing != model.LyricsTimingLine {
		return doc, nil, nil, ErrUnsupported
	}
	lines, texts := make([]Line, len(doc.Lines)), make([]string, len(doc.Lines))
	for i, line := range doc.Lines {
		// The result has no place for the singers of a duet.
		if line.Agent != nil {
			return doc, nil, nil, ErrUnsupported
		}
		lines[i] = Line{Start: audioTime(line.TimeMS, doc.OffsetMS), Text: line.Text}
		if line.EndMS != 0 {
			lines[i].End = audioTime(line.EndMS, doc.OffsetMS)
		}
		texts[i] = line.Text
	}
	languages, err := s.opts.Languages(ctx, songID)
	if err != nil {
		return doc, nil, nil, err
	}
	if len(languages) == 0 {
		languages = songlang.FromLyrics(texts)
	}
	return doc, lines, languages, nil
}

// audioTime is when a time of the lyrics comes in the audio. A positive offset
// shows the lyrics earlier.
func audioTime(ms uint64, offsetMS int64) time.Duration {
	return time.Duration(max(0, int64(ms)-offsetMS)) * time.Millisecond
}

func lyricsTime(at time.Duration, offsetMS int64) uint64 {
	return uint64(max(0, at.Milliseconds()+offsetMS))
}

func (s *Service) Plan(ctx context.Context, songID string) (Plan, error) {
	_, lines, languages, err := s.prepare(ctx, songID)
	if errors.Is(err, ErrUnsupported) {
		return Plan{}, nil
	}
	if err != nil {
		return Plan{}, err
	}
	models := ModelsFor(lines, languages)
	return Plan{Available: len(models) > 0, Download: s.missing(models)}, nil
}

func (s *Service) missing(models []*Model) (size uint64) {
	for _, m := range models {
		if !s.installed(m) {
			size += m.Size
		}
	}
	return size
}

// Create times the words of a song and uses the result as its lyrics. One song
// runs at a time.
func (s *Service) Create(ctx context.Context, songID string, report func(Status)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return ErrBusy
	}
	s.cancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()
	doc, lines, languages, err := s.prepare(ctx, songID)
	if err != nil {
		return err
	}
	models := ModelsFor(lines, languages)
	if len(models) == 0 {
		return ErrUnsupported
	}
	if err := s.opts.Engine.EnsureEngine(ctx); err != nil {
		return err
	}
	if err := s.download(ctx, songID, models, report); err != nil {
		return err
	}
	report(Status{SongID: songID, Phase: PhaseAligning})
	vocals, err := s.opts.Engine.Vocals(ctx, songID)
	if err != nil {
		return err
	}
	open := func(m *Model) (Session, error) { return s.opts.Engine.OpenSequence(ctx, s.path(m)) }
	words, err := Align(ctx, lines, languages, vocals, s.opts.Romanizer, open, func(done, total int) {
		report(Status{SongID: songID, Phase: PhaseAligning, Done: uint64(done), Total: uint64(total)})
	})
	if err != nil {
		return err
	}
	return s.opts.Lyrics.StoreAligned(ctx, doc, timedLines(doc, words))
}

func (s *Service) download(ctx context.Context, songID string, models []*Model, report func(Status)) error {
	total, before := s.missing(models), uint64(0)
	for _, m := range models {
		if s.installed(m) {
			continue
		}
		path, err := s.opts.Engine.Download(ctx, m.URL, m.Size, m.SHA256, s.opts.ModelsDir, func(done uint64, _ *uint64) {
			report(Status{SongID: songID, Phase: PhaseDownloading, Done: before + done, Total: total})
		})
		if err != nil {
			return fmt.Errorf("download %s: %w", m.ID, err)
		}
		if err := os.Rename(path, s.path(m)); err != nil {
			_ = os.Remove(path)
			return err
		}
		before += m.Size
	}
	return nil
}

func timedLines(doc model.LyricsDocument, words [][]Word) []model.LyricLine {
	out := make([]model.LyricLine, len(doc.Lines))
	for i, line := range doc.Lines {
		out[i] = model.LyricLine{TimeMS: line.TimeMS, EndMS: line.EndMS, Text: line.Text}
		if len(words[i]) == 0 {
			continue
		}
		for _, w := range words[i] {
			out[i].Words = append(out[i].Words, model.LyricWord{TimeMS: lyricsTime(w.Start, doc.OffsetMS), EndMS: lyricsTime(w.End, doc.OffsetMS), Text: w.Text})
		}
		out[i].TimeMS = out[i].Words[0].TimeMS
		out[i].EndMS = out[i].Words[len(out[i].Words)-1].EndMS
		// Lines are shown in the order of their times.
		if i+1 < len(doc.Lines) {
			out[i].TimeMS = min(out[i].TimeMS, max(line.TimeMS, doc.Lines[i+1].TimeMS))
		}
		if i > 0 {
			out[i].TimeMS = max(out[i].TimeMS, out[i-1].TimeMS)
		}
		out[i].EndMS = max(out[i].EndMS, out[i].TimeMS)
	}
	// Two lines at once are shown as a duet.
	for i := range len(out) - 1 {
		if len(out[i].Words) > 0 {
			out[i].EndMS = min(out[i].EndMS, max(out[i].TimeMS, out[i+1].TimeMS))
		}
	}
	return out
}

func (s *Service) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *Service) InstalledSize() (size uint64) {
	for _, m := range Models {
		if s.installed(m) {
			size += m.Size
		}
	}
	return size
}

func (s *Service) DeleteModels() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return ErrBusy
	}
	return os.RemoveAll(s.opts.ModelsDir)
}
