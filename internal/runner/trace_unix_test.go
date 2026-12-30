//go:build unix

package runner

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/step"
)

// filesUnder returns the text of every file, by its path from root. A link has none.
func filesUnder(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	at := os.DirFS(root)
	err := fs.WalkDir(at, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text := []byte("a link")
		if entry.Type().IsRegular() {
			text, err = fs.ReadFile(at, name)
		}
		files[name] = string(text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// lateDraw asks the example step for a note on which the stand-ins hang.
func lateDraw(t *testing.T, target *config.Target, answers *Answers) callLine {
	t.Helper()
	s, err := step.Load(t.Context(), "../../examples/delivery-note", "new")
	if err != nil {
		t.Fatal(err)
	}
	c, err := newCaller(target, s.Answer, nil, new(versions))
	if err != nil {
		t.Fatal(err)
	}
	l := lane{s, target, c, answers}
	return l.draw(t.Context(), 1, jsonl.StepInput{Input: json.RawMessage(strings.Replace(exampleInput, "broken", "hangs", 1))})
}

func TestTrace_OfALateCallLiesInTheStoreAlone(t *testing.T) {
	home, temp := useStandIns(t), t.TempDir()
	t.Setenv("TMPDIR", temp)
	// claude has the user's own home, where the conversations are not of the call.
	earlier := filepath.Join(agyState, "conversations", "earlier.db")
	if err := os.Mkdir(filepath.Dir(filepath.Join(home, earlier)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, earlier), []byte("my diary"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, call := range commands() {
		name := strings.TrimSuffix(call, "-command")
		for _, isStored := range []bool{true, false} {
			answers := openTestAnswers(t) // for real data
			dir := answers.dir
			if !isStored {
				answers = nil
			}
			line := lateDraw(t, commandTarget(call, time.Second), answers)
			got := filesUnder(t, dir)
			want := map[string]string{}
			if isStored {
				for file, text := range map[string]map[string]string{
					config.CallClaude: {"stdout": "hangs."},
					config.CallAgy:    {"stderr": "waiting", "log/cli-1.log": "response 1 begun", "conversations/this-call.db": "private", "conversations/this-call.db-wal": "hangs."},
				}[call] {
					want[file] = text
				}
			}
			if len(got) != len(want) {
				t.Errorf("%s, with a store %v: got the files %q", call, isStored, slices.Sorted(maps.Keys(got)))
			}
			var folder string
			for file, text := range got {
				at := strings.Index(file, ".1.late-1/")
				if at < 0 {
					t.Errorf("%s: %s is not in a folder of the late call", call, file)
					continue
				}
				folder = filepath.Join(dir, file[:at+len(".1.late-1")])
				if part := want[file[at+len(".1.late-1/"):]]; part == "" || !strings.Contains(text, part) {
					t.Errorf("%s: %s holds %q", call, file, text)
				}
			}

			for where, root := range map[string]string{"home": home, "temporary": temp} {
				left := filesUnder(t, root)
				delete(left, agyToken) // the stand-in's own log
				delete(left, earlier)
				if len(left) != 0 {
					t.Errorf("%s: left in the %s folder: %q", call, where, left)
				}
			}

			ending := "; a store (--store) would have kept what it had written"
			if isStored {
				ending = "; what it had written: " + folder
			}
			shown := rankLine{Error: line.Error, err: line.err}
			shown.reduce(nil)
			for reader, said := range map[string]string{"the line": line.Error, "a referee's reader, real data": whyUnread(&line, true), "rank, real data": strings.TrimPrefix(shown.Error, "a call failed: ")} {
				if !strings.HasPrefix(said, name+": no answer within 1s; it ") || !strings.HasSuffix(said, ending) || strings.Contains(said, "hangs") {
					t.Errorf("%s, with a store %v: %s is told %q", call, isStored, reader, said)
				}
			}
		}
	}
}

func TestTrace_ALaterAnswerLeavesItAndKeepsNothingMore(t *testing.T) {
	inGardenOfEach(t, func(t *testing.T, g *garden) {
		const note = "Asleep leeks are wilting."
		given := strings.Replace(walked, "Here leeks are wilting.", note, 1)
		g.timeout = 3 * time.Second
		if err := g.run(t, loadGarden(t), given); err == nil {
			t.Error("the run should fail")
		}
		var trace string
		for _, line := range g.lines(t) {
			var call stepCall
			if err := json.Unmarshal([]byte(line), &call); err != nil {
				t.Fatal(err)
			}
			if (call.Trace != "") != strings.Contains(line, note) {
				t.Errorf("want the place on the line of the late call alone, got %s", line)
			}
			if call.Trace != "" {
				trace = call.Trace
				if call.Missing != step.MissingLate || !strings.HasSuffix(call.Error, "what it had written: "+trace) {
					t.Errorf("got %s", line)
				}
			}
		}
		if !strings.HasPrefix(trace, g.store+"/") {
			t.Fatalf("the trace lies in %q, the store is %s", trace, g.store)
		}
		before := filesUnder(t, trace)
		if all := strings.Join(slices.Collect(maps.Values(before)), "\n"); !strings.Contains(all, note) {
			t.Errorf("want the note in the trace, got %q", before)
		}

		if err := os.WriteFile(g.log, []byte("woken\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		g.timeout = time.Minute
		if err := g.run(t, loadGarden(t), given); err != nil {
			t.Fatal(err)
		}
		if after := filesUnder(t, trace); !maps.Equal(before, after) {
			t.Errorf("the trace held %q and holds %q", before, after)
		}
		answers := 0
		for file := range filesUnder(t, g.store) {
			switch {
			case strings.HasSuffix(file, ".1.json"):
				answers++
			case !strings.HasPrefix(filepath.Join(g.store, file), trace+"/"):
				t.Errorf("an accepted call left %s", file)
			}
		}
		if lines := g.lines(t); answers != 3 || len(lines) != 3 || strings.Contains(strings.Join(lines, "\n"), `"trace"`) {
			t.Errorf("want three answers and no trace on their lines, got %d and\n%s", answers, strings.Join(lines, "\n"))
		}
	})
}

func TestTrace_WhatIsNotKeptIsNamed(t *testing.T) {
	dir, start := t.TempDir(), time.Now()
	traceOf := func(room int64) *trace {
		left := &trace{room: room, stopped: start.Add(90 * time.Second)}
		for _, name := range []string{"stdout", "stderr"} {
			out := &heard{last: start}
			out.text.WriteString("0123456789")
			left.addOutput(name, out)
		}
		return left
	}
	path := filepath.Join(dir, "p.1.json")
	for i, tt := range []struct {
		room  int64
		files int
		want  string
	}{
		{20, 2, "; what it had written: " + filepath.Join(dir, "p.1.late-1")},
		{19, 1, "; what it had written: " + filepath.Join(dir, "p.1.late-2") + "; not kept: stderr (no room within late_trace_mb)"},
		{9, 0, "; not kept: stdout (no room within late_trace_mb), stderr (no room within late_trace_mb)"},
	} {
		before := len(filesUnder(t, dir))
		late := traceOf(tt.room).late("x: no answer within 2m0s")
		if got := late.trace.keep(path).Error(); got != "x: no answer within 2m0s; it last wrote 1m30s before that"+tt.want {
			t.Errorf("%d: got %q", i, got)
		}
		if n := len(filesUnder(t, dir)) - before; n != tt.files {
			t.Errorf("%d: got %d files", i, n)
		}
	}

	inTheWay := filepath.Join(dir, "file")
	if err := os.WriteFile(inTheWay, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	late := traceOf(20).late("x: no answer within 2m0s").trace.keep(filepath.Join(inTheWay, "p.1.json"))
	if !strings.Contains(late.Error(), "; what it had written could not be kept: ") || late.trace.dir != "" {
		t.Errorf("got %v in %q", late, late.trace.dir)
	}
	if late := new(trace).late("x: no answer within 2m0s"); late.trace != nil || late.Error() != "x: no answer within 2m0s; it had written nothing" {
		t.Errorf("got %v", late)
	}
}
