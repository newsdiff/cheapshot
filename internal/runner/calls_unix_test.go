//go:build unix

package runner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
)

// lines returns the lines of the calls of the last run, sorted, with every fingerprint as FP.
func (g *garden) lines(t *testing.T) []string {
	t.Helper()
	text, err := os.ReadFile(strings.TrimSuffix(g.out, ".json") + ".calls.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(regexp.MustCompile(`"[0-9a-f]{64}"`).ReplaceAllString(string(text), `"FP"`)) {
		if !json.Valid([]byte(line)) {
			t.Errorf("no JSON: %s", line)
		}
		lines = append(lines, strings.TrimSuffix(line, "\n"))
	}
	slices.Sort(lines)
	return lines
}

// line is one of the stand-in's calls: the parts that every line of a prompt shares, and the rest.
func (g *garden) line(prompt, form, rest string) string {
	return `{"step":"` + prompt + `","form":"` + form + `","profile":"for-` + prompt + `","model":"model-asked","maker":"acme","call":"` + g.command +
		`","settings":{"effort":"high"},"lineup":["main"],"draw":1,"version":1,"prompt":"FP","data":"invented","cheapshot_version":"` + ownVersion + `",` + rest + `}`
}

const (
	readBeans  = `"input":{"bed":{"id":1,"name":"North wall"},"note":"The beans are growing."},"answer":{"plants":[{"first_words":"beans are","last_words":"growing","plant":"beans","quote":"beans are growing","state":"growing"}]},"sent_back":[],"recorded_faults":[]`
	leeksInput = `"input":{"bed":{"id":2,"name":"Gate"},"note":"NOTE"},`
	ownVersion = "v0.0.1-2-gabc"
	standIn    = `"command_version":"1.2.3 (stand-in)",`
)

func leeksGiven(note string) string { return strings.Replace(leeksInput, "NOTE", note, 1) }

func TestCallLines_AFailureThatEveryCallWouldShare(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		for note, isUnserved := range map[string]bool{"Barred leeks are wilting.": true, "Lost leeks are wilting.": false} {
			err := g.run(t, loadGarden(t), strings.Replace(walked, "Here leeks are wilting.", note, 1))
			if err == nil || errors.Is(err, ErrUnserved) != isUnserved {
				t.Errorf("%s: got %v", note, err)
			}
			lines := slices.DeleteFunc(g.lines(t), func(line string) bool { return !strings.Contains(line, note) })
			if len(lines) != 1 || strings.Contains(lines[0], `"missing":"unserved"`) != isUnserved || strings.Contains(lines[0], `"missing"`) != isUnserved {
				t.Errorf("%s: got %q", note, lines)
			}
		}
	})
}

func TestCallLines_AnAnswerSentBackAndThenTheStore(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		given := strings.Replace(walked, "Here leeks", "Smudged: smudged leeks", 1)
		if err := g.run(t, loadGarden(t), given); err != nil {
			t.Fatal(err)
		}
		var beansCost, leeksCost string
		if g.command == config.CallClaude {
			beansCost, leeksCost = `"cost_usd":0.01,`, `"cost_usd":0.03,`
		}
		want := func(source string) []string {
			return []string{
				g.line("advise", "only", standIn+source+`"input":{"sheet":"1 North wall\n  beans [well] beans are growing","gone":[]},"answer":{"advice":"Water them."},"sent_back":[],"recorded_faults":[]`),
				g.line("read-bed", "new", standIn+source+`"usage":{"input_tokens":30,"output_tokens":7},`+beansCost+readBeans),
				g.line("read-bed", "new", standIn+source+`"usage":{"input_tokens":70,"output_tokens":14},`+leeksCost+leeksGiven("Smudged: smudged leeks are wilting.")+
					`"answer":{"plants":[{"first_words":"leeks are","last_words":"wilting","plant":"leeks","quote":"leeks are wilting","state":"wilting"}]},"sent_back":[["a plant grows or wilts"]],"recorded_faults":[]`),
			}
		}
		if got := g.lines(t); !slices.Equal(got, want(`"from_store":false,`)) {
			t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want(`"from_store":false,`), "\n"))
		}

		if err := g.run(t, loadGarden(t), given); err != nil {
			t.Fatal(err)
		}
		if got := g.lines(t); !slices.Equal(got, want(`"from_store":true,`)) {
			t.Errorf("from the store: got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want(`"from_store":true,`), "\n"))
		}

		// Without an unread note no call is made, and the lines of the run before do not stay.
		if err := g.run(t, loadGarden(t), `{"beds":[{"id":1,"name":"North wall"}],"notes":[],"logs":[],"last_sheet":[],"advice":""}`); err != nil {
			t.Fatal(err)
		}
		if got := g.lines(t); got != nil {
			t.Errorf("a run without a call: got\n%s", strings.Join(got, "\n"))
		}
	})
}

func TestCallLines_AFailureLeavesALineWithItsError(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		name := strings.TrimSuffix(g.command, "-command")
		for word, tt := range map[string]struct {
			timeout time.Duration
			want    string
		}{
			"Asleep":     {3 * time.Second, `"sent_back":[],"error":"` + name + `: no answer within 3s; it `},
			"Lost":       {time.Minute, `"sent_back":[],"error":"` + name + `: exit status 1; `},
			"Torn, torn": {time.Minute, `"sent_back":[["a plant grows or wilts"]],"error":"no answer accepted, tries: 2, the last: a plant grows or wilts","missing":"refused"}`},
		} {
			g.timeout = tt.timeout
			note := word + " leeks are wilting."
			if err := g.run(t, loadGarden(t), strings.Replace(walked, "Here leeks are wilting.", note, 1)); err == nil {
				t.Errorf("%s: the run should fail", word)
			}
			lines := g.lines(t)
			i := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, tt.want) })
			if i < 0 || !strings.Contains(lines[i], leeksGiven(note)) || !strings.Contains(lines[i], `"from_store":false`) || strings.Contains(lines[i], `"answer"`) || (word == "Lost" && strings.Contains(lines[i], `"missing"`)) {
				t.Errorf("%s: want a line with its input and %s, got\n%s", word, tt.want, strings.Join(lines, "\n"))
			}
		}

		// The refused draw is in the store, and the run that asks once more names it too.
		if err := os.WriteFile(g.log, []byte("glued\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := g.run(t, loadGarden(t), strings.Replace(walked, "Here leeks", "Torn, torn leeks", 1)); err != nil {
			t.Fatal(err)
		}
		var torn []string
		for _, line := range g.lines(t) {
			if strings.Contains(line, "Torn") {
				torn = append(torn, line)
			}
		}
		if len(torn) != 2 || !strings.Contains(torn[0], `"draw":1,`) || !strings.Contains(torn[0], `"from_store":true`) || !strings.Contains(torn[0], `"error":"no answer accepted`) ||
			!strings.Contains(torn[1], `"draw":2,`) || !strings.Contains(torn[1], `"from_store":false`) || !strings.Contains(torn[1], `"answer":{`) {
			t.Errorf("want both draws of the torn note, got\n%s", strings.Join(torn, "\n"))
		}
	})
}

func TestCallLines_AStoppedRunLeavesThoseThatEnded(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		g.signalAtTwoCalls(t, 1)
		given := strings.Replace(strings.ReplaceAll(threeBeds, "PACE", "Slow"), "Slow: leeks", "Slow, smudged: leeks", 1)
		if err := g.run(t, loadGarden(t), given); !errors.Is(err, errStopped) {
			t.Errorf("got %v", err)
		}
		lines := g.lines(t)
		if len(lines) != 2 || !strings.Contains(lines[0], `"answer":{"plants":[`) || strings.Contains(lines[0], `"error"`) ||
			!strings.HasSuffix(lines[1], `"sent_back":[],"error":"stopped by a signal; the last answer was not sent back: a plant grows or wilts"}`) {
			t.Errorf("want the bed that was read and the one refused at the stop, got\n%s", strings.Join(lines, "\n"))
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(g.out), "*")); len(left) != 1 {
			t.Errorf("want the lines alone, got %v", left)
		}
	})
}

func TestCallLines_ARefusedRunLeavesThoseOfTheOneBefore(t *testing.T) {
	g := newGarden(t, config.CallClaude)
	if err := g.run(t, loadGarden(t), walked); err != nil {
		t.Fatal(err)
	}
	before := g.lines(t)
	if err := g.run(t, loadGarden(t), `{}`); err == nil || !slices.Equal(g.lines(t), before) {
		t.Errorf("got %v and\n%s", err, strings.Join(g.lines(t), "\n"))
	}
}
