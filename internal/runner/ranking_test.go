package runner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/newsdiff/cheapshot/internal/config"
	"github.com/newsdiff/cheapshot/internal/step"
)

const rankLineup = `
default: main
lineups:
  main:  {extraction: small, judgement: small, sort: rival}
  kin:   {extraction: cousin, judgement: small}
  odd:   {extraction: odd, judgement: small}
  rival: {extraction: rival, judgement: small}
  same:  {extraction: small, judgement: rival, sort: rival}
profiles:
  small:  {maker: a, model: m-small, call: claude-command}
  cousin: {maker: a, model: m-cousin, call: claude-command}
  odd:    {maker: b, model: "m|odd", call: claude-command}
  rival:  {maker: b, model: m-rival, call: claude-command}
  apart:  {maker: a, model: m-small, call: openai-compatible, connection: none, settings: {seed: 1}}
`

func examplePack(t *testing.T) *step.Pack {
	t.Helper()
	packs, err := step.LoadPacks(t.Context(), "../../examples/delivery-note", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return packs[0]
}

func rankingLineup(t *testing.T) *config.Lineup {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lineup.yaml")
	if err := os.WriteFile(path, []byte(rankLineup), 0o600); err != nil {
		t.Fatal(err)
	}
	lineup, err := config.LoadLineup(path)
	if err != nil {
		t.Fatal(err)
	}
	return lineup
}

// scored makes a run out of one text for each case, with a letter for each draw: P passed, R passed on
// the second try, F failed a row, N no kept answer after two tries.
func scored(t *testing.T, lineup *config.Lineup, profile string, pack *step.Pack, cases ...string) *ranked {
	t.Helper()
	target, err := lineup.Stored(profile)
	if err != nil {
		t.Fatal(err)
	}
	r := &ranked{lane: &lane{target: target}, pack: pack}
	for i, draws := range cases {
		for _, letter := range draws {
			isPassed := letter == 'P' || letter == 'R'
			holds := make([]bool, len(pack.Cases[i].Rows()))
			for n := range holds {
				holds[n] = isPassed || (letter == 'F' && n > 0)
			}
			line := rankLine{Case: pack.Cases[i].Name, Passed: new(isPassed), holds: holds, RecordedFaults: []step.RecordedFault{}}
			line.Answers = []rankAnswer{givenAnswer(2000)}
			if letter == 'N' {
				line.Error, line.RecordedFaults = "no answer accepted", nil
			}
			if letter == 'N' || letter == 'R' {
				line.Answers = append(line.Answers, givenAnswer(2000))
			}
			r.lines = append(r.lines, line)
		}
	}
	return r
}

func givenAnswer(latencyMs int64) rankAnswer {
	return rankAnswer{answer: answer{
		ReportedModel: "m-reported", latencyMs: latencyMs, arrivedAt: time.Date(2027, 1, 9, 23, 59, 0, 0, time.UTC),
	}}
}

func TestRanking_ACasePassesInMoreThanHalfOfTheDraws(t *testing.T) {
	lineup := rankingLineup(t)
	pack := examplePack(t) // keys of 4 rows and of 2
	for name, tt := range map[string]struct {
		draws                                int
		cases                                [2]string
		passed, worst, best, first, rowsHeld int
	}{
		"odd, most pass":           {3, [2]string{"PPF", "FPP"}, 2, 1, 2, 6, 6},
		"odd, most fail":           {3, [2]string{"PFF", "FFF"}, 0, 0, 1, 6, 4},
		"even, a tie is no pass":   {2, [2]string{"PF", "PP"}, 1, 1, 2, 4, 5},
		"even, more than half":     {4, [2]string{"PPPF", "PFPF"}, 1, 0, 2, 8, 5},
		"no kept answer is a fail": {1, [2]string{"N", "P"}, 1, 1, 1, 1, 2},
		"no kept answer in a tie":  {2, [2]string{"NP", "PP"}, 1, 1, 2, 3, 2},
		"kept on the second try":   {1, [2]string{"R", "P"}, 2, 2, 2, 1, 6},
	} {
		row := scored(t, lineup, "small", pack, tt.cases[0], tt.cases[1]).score(tt.draws)
		if row.passed != tt.passed || row.worst != tt.worst || row.best != tt.best || row.firstTries != tt.first || row.rowsHeld != tt.rowsHeld || row.rows != 6 {
			t.Errorf("%s: got %+v, want %+v", name, *row, tt)
		}
	}
}

func TestRanking_WhatTheCallsReported(t *testing.T) {
	lineup := rankingLineup(t)
	r := scored(t, lineup, "small", examplePack(t), "NP", "PP") // five calls, four draws
	for i, ms := range []int64{9000, 1000} {
		r.lines[0].Answers[i].latencyMs = ms
	}
	r.lines[1].RecordedFaults = []step.RecordedFault{{Check: "one", Items: 3}, {Check: "two", Items: 1}}
	r.lines[2].RecordedFaults = []step.RecordedFault{{Check: "one", Items: 1}}
	row := r.score(2)
	if row.medianTime != "2 s" || row.recorded != 3 || row.reported != "m-reported" || row.lastAnswer != "2027-01-09" {
		t.Errorf("got %+v", *row)
	}

	r.lines[0].Answers[1].latencyMs = 5000 // 2, 2, 2, 5, 9
	r.lines[3].Answers = append(r.lines[3].Answers, givenAnswer(8000))
	r.lines[3].Answers[1].ReportedModel = ""
	if row = r.score(2); row.medianTime != "4 s" || row.reported != "m-reported, not reported" { // 2, 2, 2, 5, 8, 9: 3.5
		t.Errorf("an even number of calls: got %+v", *row)
	}

	r.lines[1].Answers[0].arrivedAt = r.lines[1].Answers[0].arrivedAt.Add(2 * time.Minute) // past midnight, and not the last
	if row = r.score(2); row.lastAnswer != "2027-01-10" {
		t.Errorf("want the day of the latest call, got %s", row.lastAnswer)
	}

}

func TestRanking_AShortCall(t *testing.T) {
	if got := seconds(999); got != "under 1 s" {
		t.Errorf("got %s", got)
	}
}

func TestRanking_HoldsAgainstTheDefault(t *testing.T) {
	byDefault := &pageRow{worst: 5, best: 7}
	for want, rows := range map[string][]*pageRow{
		"holds":       {{worst: 1, best: 5}, {worst: 6, best: 6}, {worst: 8, best: 9}},
		"falls short": {{worst: 1, best: 4}},
		"the default": {byDefault},
	} {
		for _, row := range rows {
			if got := row.against(byDefault); got != want {
				t.Errorf("%d–%d against %d–%d: got %q, want %q", row.worst, row.best, byDefault.worst, byDefault.best, got, want)
			}
		}
	}
	if got := byDefault.against(nil); got != "not known" {
		t.Errorf("without a run of the default: got %q", got)
	}
}

// contestOf holds the runs against the line-ups for a prompt of the tier extraction.
func contestOf(t *testing.T, lineup *config.Lineup, name string, runs ...*ranked) *Contest {
	t.Helper()
	choices, err := lineup.Choices(config.Served{Prompt: name, Tier: "extraction"}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := &Contest{Prompt: step.Prompt{Name: name, Dir: filepath.Join("root", "group", "1-first", name), Workflow: "group/1-first"}}
	for _, one := range runs {
		i := slices.IndexFunc(c.Forms, func(f *FormContest) bool { return f.Pack == one.pack })
		if i < 0 {
			i = len(c.Forms)
			c.Forms = append(c.Forms, &FormContest{Pack: one.pack, Choices: choices})
		}
		c.Forms[i].asked = append(c.Forms[i].asked, one)
	}
	return c
}

// pageOf leaves out what stands above the first form.
func pageOf(t *testing.T, draws int, lineup *config.Lineup, runs ...*ranked) string {
	t.Helper()
	c := contestOf(t, lineup, "delivery-note", runs...)
	page := (&Ranking{draws, []*Contest{c}}).page(c, lineup, " Guide.\n")
	if !strings.HasPrefix(page, rankingNotice+"# delivery-note: ranking\n\nOne table per form, one row per profile. Guide.\n\n## ") {
		t.Errorf("got %s", page)
	}
	return page[strings.Index(page, "\n## ")+1:]
}

func TestRanking_Page(t *testing.T) {
	lineup := rankingLineup(t)
	pack := examplePack(t)
	got := pageOf(t, 3, lineup,
		scored(t, lineup, "odd", pack, "PPP", "PPF"),
		scored(t, lineup, "rival", pack, "FFF", "NFF"),
		scored(t, lineup, "small", pack, "PPP", "FPP"),
		scored(t, lineup, "apart", pack, "FPP", "FPP"),
	)
	want := "## Form: new — prompt version 1 (`" + pack.Step.Fingerprint()[:8] + "`), invented pack of 2 cases (`" + pack.Fingerprint[:8] + "`)" + `

| Profile | Settings | Line-ups | Model asked for | Model reported | Maker | Draws | Cases passed | Spread | Against the default | Accepted without a retry | Recorded faults | Key rows held | Median time | Run on |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| small | – | main, same | m-small | m-reported | a | 3 | 2 of 2 | 1–2 | the default | 6 of 6 | 0 | 6 of 6 | 2 s | 2027-01-09 |
| cousin | – | kin | m-cousin | – | a | – | not yet run | – | – | – | – | – | – | – |
| odd | – | odd | m\|odd | m-reported | b | 3 | 2 of 2 | 1–2 | holds | 6 of 6 | 0 | 6 of 6 | 2 s | 2027-01-09 |
| rival | – | rival | m-rival | m-reported | b | 3 | 0 of 2 | 0–0 | falls short | 5 of 6 | 0 | 4 of 6 | 2 s | 2027-01-09 |
| apart | ` + "`{\"seed\":1}`" + ` | – | m-small | m-reported | a | 3 | 2 of 2 | 0–2 | holds | 6 of 6 | 0 | 6 of 6 | 2 s | 2027-01-09 |

**Tier: extraction.** Default by ` + "`lineup.yaml`" + `: small. Profiles that hold beside it: odd, apart. Holds on another maker's model: yes (odd holds: 1–2 against 1–2).

**Cases a profile fails** in one draw or more:

| Case | Draws passed |
|---|---|
| corrected-at-the-end | rival 0 of 3, apart 2 of 3 |
| line-not-named | small 2 of 3, odd 2 of 3, rival 0 of 3, apart 2 of 3 |
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestRanking_Overview(t *testing.T) {
	lineup := rankingLineup(t)
	pack, again := examplePack(t), examplePack(t)
	again.Step.Form = "again"
	first := contestOf(t, lineup, "weigh",
		scored(t, lineup, "small", pack, "PPP", "FPP"), scored(t, lineup, "odd", pack, "PPP", "PPP"), scored(t, lineup, "apart", pack, "FFF", "PPP"),
		scored(t, lineup, "small", again, "PPP", "PPP"))
	second := contestOf(t, lineup, "sort", scored(t, lineup, "rival", pack, "PPP", "PPP"))
	second.Workflow = "group/2-second"
	page := (&Ranking{3, []*Contest{first, second}}).overview("root", lineup)
	want := rankingNotice + `# Ranking

| Workflow | Prompt | Form | small | rival | cousin | odd | apart<br>` + "`{\"seed\":1}`" + ` |
|---|---|---|---|---|---|---|---|
| group/1-first | [weigh](group/1-first/weigh/ranking.md) | new | **2 of 2 (1–2), 2 s** | not yet run | not yet run | 2 of 2 (2–2), 2 s | 1 of 2 (1–1), 2 s |
|  | [weigh](group/1-first/weigh/ranking.md) | again | **2 of 2 (2–2), 2 s** | not yet run | not yet run | not yet run | – |
| group/2-second | [sort](group/1-first/sort/ranking.md) | new | – | **2 of 2 (2–2), 2 s** | not yet run | not yet run | – |

Each prompt is held to its own test cases, each case in 3 draws. `
	if !strings.HasPrefix(page, want) || !strings.HasSuffix(page, "\n\n"+rankingGuide) {
		t.Errorf("got\n%s\nwant\n%s", page, want)
	}
}

func TestRanking_PageWhereNoneHolds(t *testing.T) {
	lineup := rankingLineup(t)
	pack := examplePack(t)
	pack.Cases = pack.Cases[:1]
	pack.Cases[0].Data = step.DataReal
	got := pageOf(t, 1, lineup, scored(t, lineup, "small", pack, "P"), scored(t, lineup, "cousin", pack, "F"))
	for _, want := range []string{
		"real pack of 1 case (`",
		"small. Profiles that hold beside it: none. Holds on another maker's model: not known, no other maker's model has been run on this form.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestRanking_PageOfWhatIsNotKnown(t *testing.T) {
	lineup := rankingLineup(t)
	pack := examplePack(t)
	pack.Step.IsSealed = false
	got := pageOf(t, 1, lineup, scored(t, lineup, "odd", pack, "P", "P"))
	for _, want := range []string{
		"prompt version 1, not sealed (`",
		"| odd | – | odd | m\\|odd | m-reported | b | 1 | 2 of 2 | 2–2 | not known |",
		"small. Profiles that hold beside it: not known, small has not been run on this form. Holds on another maker's model: not known, small has not",
		"**Cases a profile fails** in one draw or more: none.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

// exampleContest is the example's prompt with every profile of its line-up read from the store alone.
func exampleContest(t *testing.T, lineup *config.Lineup) *Contest {
	t.Helper()
	pack := examplePack(t)
	f := &FormContest{Pack: pack}
	var err error
	if f.Choices, err = lineup.Choices(pack.Step.Served(), false); err != nil {
		t.Fatal(err)
	}
	for _, choice := range f.Choices {
		target, err := lineup.Stored(choice.Profile)
		if err != nil {
			t.Fatal(err)
		}
		f.Stored = append(f.Stored, target)
	}
	return &Contest{Prompt: step.Prompt{Dir: "../../examples/delivery-note"}, Forms: []*FormContest{f}}
}

var errNoFence = errors.New("no fence is to be had")

func TestContest_AProfileThatIsOnlyReadNeedsNoCommandOfThisMachine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lineup.yaml")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(rankLineup, "claude-command", "agy-command")), 0o600); err != nil {
		t.Fatal(err)
	}
	lineup, err := config.LoadLineup(path)
	if err != nil {
		t.Fatal(err)
	}
	c := exampleContest(t, lineup)
	if err := c.open(t.Context(), t.TempDir(), 1, errNoFence, new(versions)); err != nil {
		t.Errorf("read from the store alone: %v", err)
	}
	c.Forms[0].Targets, c.Forms[0].Stored = c.Forms[0].Stored[:1], nil
	if err := c.open(t.Context(), t.TempDir(), 1, errNoFence, new(versions)); err == nil || !strings.Contains(err.Error(), errNoFence.Error()) {
		t.Errorf("asked: %v", err)
	}
}

func TestWritePage_TheExamplesPageIsWhatIsWritten(t *testing.T) {
	lineup, err := config.LoadLineup("../../examples/lineup.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, store := exampleContest(t, lineup), t.TempDir()
	s, careful := c.Forms[0].Pack.Step, c.Forms[0].Stored[0]
	answers, err := OpenAnswers(store, s, careful.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	line := func(id, state, remark, first, last string) string {
		return `{"order_line":"` + id + `","state":"` + state + `","remark":"` + remark + `","first_words":"` + first + `","last_words":"` + last + `"}`
	}
	for i, text := range []string{
		line("o1", "short", "two are missing", "Counted again", "not there") + "," + line("o2", "complete", "", "", ""),
		line("o1", "damaged", "a cracked leg", "One of", "it aside") + "," + line("o2", "short", "not named", "", ""),
	} {
		prompt, input := s.Texts(c.Forms[0].Pack.Cases[i].Input)
		key := answerKey{s.Name, s.Form, step.Fingerprint(prompt, string(s.Answer)), step.Fingerprint(input), careful.Name, careful.Model, careful.SettingsText(), 1}
		stored := storedAnswer{
			answerKey: key, answer: answer{Text: `{"lines":[` + text + `]}`, ReportedModel: careful.Model},
			ArrivedAt: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC), LatencyMs: 9000,
		}
		if err := answers.write(answers.path(&key), &stored); err != nil {
			t.Fatal(err)
		}
	}
	ranking, err := Rank(t.Context(), []*Contest{c}, store, "", "", 1, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ranking.md")
	if err := ranking.WritePage(path, lineup); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	want, wantErr := os.ReadFile("../../examples/delivery-note/ranking.md")
	if err != nil || wantErr != nil || !bytes.Equal(got, want) {
		t.Errorf("rank would write another page (%v, %v):\n%s", err, wantErr, got)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o044 != 0o044 {
		t.Errorf("a page is for every reader of the project, got %v, %v", info, err)
	}
}

func TestReduce_AnAnswerTheStoreDidNotTakeIsNotOnTheLine(t *testing.T) {
	err := fmt.Errorf("%w: no space left; the lines are: Quillhaven", errUnstored)
	line := rankLine{Error: err.Error(), err: err, Answers: []rankAnswer{{answer: answer{Text: "Quillhaven"}}}}
	line.reduce(nil)
	if line.Error != "the answer could not be stored, standard error says where it is" || line.Answers[0].Text != "" {
		t.Errorf("got %+v", line)
	}
}
