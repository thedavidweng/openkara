package align

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/romanize"
)

func texts(units []unit) []string {
	out := make([]string, len(units))
	for i, u := range units {
		out[i] = u.text
	}
	return out
}

func TestUnitsKeepTheWholeLine(t *testing.T) {
	for line, want := range map[string][]string{
		"你好，世界":                {"你", "好，", "世", "界"},
		"(Oh) don't stop, now": {"(Oh) ", "don't ", "stop, ", "now"},
		"我 love you 吗？":        {"我 ", "love ", "you ", "吗？"},
		"听 (风) 說":              {"听 ", "(风) ", "說"},
	} {
		got := texts(splitUnits(line))
		if !slices.Equal(got, want) || strings.Join(got, "") != line {
			t.Errorf("%q: %q", line, got)
		}
	}
}

func TestChineseCharactersGetPhones(t *testing.T) {
	for _, language := range []string{"zh", "yue"} {
		p := newPlan([]Line{{Text: "女儿，绿色旅行"}, {Text: "重庆 love"}}, []string{language})
		if err := p.dialect.setPhones(romanize.New(), p.units); err != nil {
			t.Fatal(err)
		}
		for _, units := range p.units {
			for _, u := range units {
				if (len(u.tokens) > 0) != strings.ContainsFunc(u.text, isHan) || slices.Contains(u.tokens, 0) {
					t.Errorf("%s %q: %v", language, u.text, u.tokens)
				}
			}
		}
	}
}

func TestLatinTokensSpellWithTheLettersOfTheModel(t *testing.T) {
	spell := func(word string) string {
		var out strings.Builder
		for _, token := range latinTokens(word) {
			out.WriteRune([]rune(latinLabels)[token])
		}
		return out.String()
	}
	for word, want := range map[string]string{"Don’t,": "don't", "Déjà": "deja", "Für": "für", "42": "", "'": ""} {
		if got := spell(word); got != want {
			t.Errorf("%q is spelled %q", word, got)
		}
	}
}

func TestModelsFollowTheLanguagesOfTheLines(t *testing.T) {
	chinese, english, japanese := Line{Text: "你好"}, Line{Text: "hello"}, Line{Text: "君が好き"}
	for name, test := range map[string]struct {
		lines     []Line
		languages []string
		want      []*Model
	}{
		"chinese":                  {[]Line{chinese}, nil, []*Model{ChineseModel}},
		"both":                     {[]Line{english, chinese}, []string{"zh", "en"}, []*Model{LatinModel, ChineseModel}},
		"one english line":         {append(slices.Repeat([]Line{chinese}, 20), english), []string{"zh"}, []*Model{ChineseModel}},
		"kanji in a japanese song": {[]Line{japanese, chinese}, []string{"ja"}, nil},
	} {
		if got := ModelsFor(test.lines, test.languages); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestSimilarityPathSkipsSilenceAndUnheardTokens(t *testing.T) {
	// Two words of two phones. Frames 0 and 5 are silent, and the third phone
	// is never heard.
	sounding := []int{-1, 0, 0, 1, 1, -1, 3, 3}
	sim := make([]float32, len(sounding)*4)
	for frame, token := range sounding {
		for i := range 4 {
			sim[frame*4+i] = -1
			if i == token {
				sim[frame*4+i] = 1
			}
		}
	}
	spans := decodeSimilarity(sim, len(sounding), 4, func(i int) bool { return i == 2 })
	if spans[0] != (span{1, 3}) || spans[1] != (span{3, 5}) || !spans[2].empty() || spans[3] != (span{6, 8}) {
		t.Fatalf("spans: %v", spans)
	}
	if score := similarityScore(sim, spans); math.Abs(score-0.75) > 1e-6 {
		t.Fatalf("score %v", score)
	}
}

// letters returns logits in which each frame is surely one label.
func letters(classes int, labels ...int) []float32 {
	logits := make([]float32, len(labels)*classes)
	for frame, label := range labels {
		logits[frame*classes+label] = 20
	}
	return logits
}

func TestCTCPathNeedsABlankBetweenEqualLetters(t *testing.T) {
	logits := letters(4, 0, 2, 2, 0, 2, 3, 0)
	spans := decodeCTC(logits, 7, 4, 0, []int{2, 2, 3})
	if !slices.Equal(spans, []span{{1, 3}, {4, 5}, {5, 6}}) {
		t.Fatalf("spans: %v", spans)
	}
	if score := ctcScore(logits, 4, 1, []int{2, 2, 3}, spans); score < 0.99 {
		t.Fatalf("score %v", score)
	}
	if decodeCTC(logits, 2, 4, 0, []int{2, 2, 3}) != nil {
		t.Fatal("three letters fit in two frames")
	}
}

func TestUnheardWordsShareTheTimeBetweenTheirNeighbors(t *testing.T) {
	ms := time.Millisecond
	got := words([]unit{{text: "a "}, {text: "b "}, {text: "c "}, {text: "d"}}, []timeSpan{{100 * ms, 200 * ms}, {}, {}, {600 * ms, 700 * ms}}, time.Second)
	if got[1].Start != 1200*ms || got[1].End != 1400*ms || got[2].Start != 1400*ms || got[2].End != 1600*ms {
		t.Fatalf("words: %v", got)
	}
}

// fakeSession hears "hi you" 0.4 seconds after the start of each clip, or
// nothing that fits.
type fakeSession struct{ silent bool }

func (f fakeSession) RunSequence(_ context.Context, inputs map[string][]float32) ([]float32, []int64, error) {
	frames := len(inputs["audio"]) / 320
	labels := make([]int, frames)
	if !f.silent {
		for i, r := range "hi|you" {
			labels[20+5*i] = strings.IndexRune(latinLabels, r)
		}
	}
	return letters(34, labels...), []int64{1, int64(frames), 34}, nil
}
func (fakeSession) Close() error { return nil }

type fakeEngine struct {
	silent    bool
	downloads int
}

func (f *fakeEngine) EnsureEngine(context.Context) error { return nil }
func (f *fakeEngine) OpenSequence(context.Context, string) (Session, error) {
	return fakeSession{f.silent}, nil
}
func (f *fakeEngine) Vocals(context.Context, string) (audio.PCM, error) {
	return audio.PCM{SampleRate: 16000, Channels: 2, Samples: make([]float32, 2*16000*10)}, nil
}
func (f *fakeEngine) Download(_ context.Context, _ string, size uint64, _, dir string, progress func(uint64, *uint64)) (string, error) {
	f.downloads++
	progress(size, nil)
	path := filepath.Join(dir, "part")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return "", err
	}
	return path, os.Truncate(path, int64(size))
}

type fakeLyrics struct {
	doc    model.LyricsDocument
	stored []model.LyricLine
}

func (f *fakeLyrics) Lyrics(context.Context, string) (model.LyricsDocument, error) { return f.doc, nil }
func (f *fakeLyrics) StoreAligned(_ context.Context, _ model.LyricsDocument, lines []model.LyricLine) error {
	f.stored = lines
	return nil
}

func TestTimedLinesStayInOrderAndDoNotOverlap(t *testing.T) {
	doc := model.LyricsDocument{Lines: []model.LyricLine{{TimeMS: 1000}, {TimeMS: 1200}, {TimeMS: 5000}}}
	ms := time.Millisecond
	got := timedLines(doc, [][]Word{{{Start: 1100 * ms, End: 1450 * ms}}, {{Start: 900 * ms, End: 1050 * ms}}, nil})
	for i, want := range [][2]uint64{{1100, 1100}, {1100, 1100}, {5000, 0}} {
		if got[i].TimeMS != want[0] || got[i].EndMS != want[1] {
			t.Errorf("line %d: %d to %d, want %v", i, got[i].TimeMS, got[i].EndMS, want)
		}
	}
}

func TestSimilarityPathSurvivesAnyModelOutput(t *testing.T) {
	bad := []float32{float32(math.NaN()), float32(math.Inf(1)), negInf, 0, 1}
	for seed := range 2000 {
		sim := make([]float32, 6*4)
		for i := range sim {
			sim[i] = bad[(seed*(i+7)+i*i)%len(bad)]
		}
		decodeSimilarity(sim, 6, 4, func(i int) bool { return seed>>i&1 == 0 })
	}
}

func TestServiceTimesTheWordsOfASong(t *testing.T) {
	ctx := context.Background()
	engine := &fakeEngine{}
	lyrics := &fakeLyrics{doc: model.LyricsDocument{
		// The lyrics are shown 500 ms early, so the first line is sung at 1.5 s.
		OffsetMS: 500, Timing: model.LyricsTimingLine,
		Lines: []model.LyricLine{{TimeMS: 2000, Text: "Hi you"}, {TimeMS: 5000, Text: "Привет"}},
	}}
	service := NewService(Options{
		ModelsDir: filepath.Join(t.TempDir(), "models"), Engine: engine, Lyrics: lyrics, Romanizer: romanize.New(),
		Languages: func(context.Context, string) ([]string, error) { return nil, nil },
	})
	plan, err := service.Plan(ctx, "song")
	if err != nil || !plan.Available || plan.Download != LatinModel.Size {
		t.Fatalf("plan %+v, %v", plan, err)
	}
	var phases []Phase
	if err := service.Create(ctx, "song", func(s Status) { phases = append(phases, s.Phase) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Compact(phases), []Phase{PhaseDownloading, PhaseAligning}) {
		t.Fatalf("phases %v", phases)
	}
	// The clip starts at 0.9 s, "hi" at 0.4 s in it and "you" 0.3 s later.
	hi, you := lyrics.stored[0].Words[0], lyrics.stored[0].Words[1]
	if hi.TimeMS != 1776 || you.TimeMS != 2076 || hi.Text+you.Text != "Hi you" || lyrics.stored[0].TimeMS != hi.TimeMS {
		t.Fatalf("words %+v", lyrics.stored[0])
	}
	if other := lyrics.stored[1]; len(other.Words) != 0 || other.TimeMS != 5000 {
		t.Fatalf("a line without a model changed: %+v", other)
	}

	engine.silent = true
	if err := service.Create(ctx, "song", func(Status) {}); !errors.Is(err, ErrMismatch) {
		t.Fatalf("lyrics that do not fit: %v", err)
	}
	if engine.downloads != 1 || service.InstalledSize() != LatinModel.Size {
		t.Fatalf("%d downloads, %d bytes", engine.downloads, service.InstalledSize())
	}
	if err := service.DeleteModels(); err != nil || service.InstalledSize() != 0 {
		t.Fatalf("delete: %v", err)
	}
	lyrics.doc.Timing = model.LyricsTimingWord
	if plan, err := service.Plan(ctx, "song"); err != nil || plan.Available {
		t.Fatalf("word-timed lyrics: %+v, %v", plan, err)
	}
}
