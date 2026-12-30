package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/newsdiff/cheapshot/internal/step"
)

// CheckPage refuses a page while a kind of fault is counted by nothing, and while the referees, nil for none, are not
// proved.
func CheckPage(ctx context.Context, root string, table *step.FaultTable, referees *Referees) error {
	if notice := table.Notice(); notice != "" {
		return fmt.Errorf("no page is written of a count that is not whole: %s", strings.TrimSpace(notice))
	}
	if referees == nil {
		return nil
	}
	if err := referees.proved(ctx, root); err != nil {
		return fmt.Errorf("no page is written: %w; cheapshot score --prove says which", err)
	}
	return nil
}

// WritePage writes the page of the scores to a file.
func (s *Scores) WritePage(path string) error {
	return step.WriteProjectFile(path, "*This page is written by `cheapshot score` from the lines of calls, never edited by hand.*\n\n"+s.Page())
}

// Notice says what the count leaves out, "" for nothing.
func (s *Scores) Notice() string { return s.table.Notice() + strings.Join(s.notices, "") }

// Page names line-ups and kinds of fault, never a model, a maker or a word of an answer.
func (s *Scores) Page() string {
	var out strings.Builder
	var weights []string
	for _, class := range step.Classes {
		weights = append(weights, fmt.Sprintf("%d × %s", s.table.Weights[class], class))
	}
	readers := "Nobody has read the answers for more."
	if s.isRead {
		readers = "Two referees, models that serve no line-up here, read each answer too, without being told whose it is: what both find counts, and what only one finds is undecided and counts for nobody until a person has ruled. Of whole runs they read the reviewing prompts alone."
	}
	fmt.Fprintf(&out, `# Scores

Score = 100 − 100 × (%s) ÷ answers owed, for each prompt and each line-up of models. The kinds of fault and their classes stand in `+"`%s`"+`. Only faults count: how much an answer reports is no part of a score, and one that finds nothing to report is complete.

**Bold** is the winner: a line-up whose score still leads when each other one is forgiven its gravest fault. Otherwise the two are level, and more draws or more cases settle it. The faults are those that the checks of a prompt, the keys of the test cases and the prompts that review another's answers found. %s
`, strings.Join(weights, " + "), step.FaultsFile, readers)
	if len(s.cases.calls) > 0 {
		apart := ""
		if slices.ContainsFunc(s.cases.rows, func(r *scoreRow) bool { return r.form != "" }) {
			apart = " A prompt whose forms one line-up has answered by different models has a row for each form."
		}
		fmt.Fprintf(&out, "\n## Each prompt on its test cases\n\nEvery line-up is given the same inputs.%s\n", apart)
		s.cases.write(&out)
	}
	if len(s.runs.calls) > 0 {
		out.WriteString("\n## Whole runs\n\nEvery line-up starts from the same material, and each later prompt is given what its own line-up made before it. What a reviewing prompt corrects or holds back counts for the prompt that wrote it. Each line-up is reviewed by its own models, and a strict one finds more than a lax one.\n")
		s.runs.write(&out)
	}
	return out.String()
}

func (b *board) write(out *strings.Builder) {
	var labels []string
	for _, r := range b.rows {
		for _, col := range r.columns {
			if label := r.label(col); !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
	}
	out.WriteString("\n")
	writeHeader(out, slices.Concat([]string{"Prompt"}, labels, []string{"Winner"})...)
	for _, r := range b.rows {
		best, said := r.winner(b.barred)
		cells := []string{r.name()}
		for _, label := range labels {
			cell := "–"
			if i := slices.IndexFunc(r.columns, func(col *column) bool { return r.label(col) == label }); i >= 0 {
				if cell = r.columns[i].shown(); r.columns[i] == best {
					cell = "**" + cell + "**"
				}
			}
			cells = append(cells, cell)
		}
		writeCells(out, append(cells, said)...)
	}
	if b.hasCost() {
		b.writeCostOverview(out, labels)
	}
	writeLeftOut(out, b.leftOut)
	for _, r := range b.rows {
		r.write(out, b.isRuns)
	}
	writeKinds(out, "**Not ours**: made by none of the answers here, listed and charged to none:", b.notOurs)
}

func (b *board) hasCost() bool {
	return slices.ContainsFunc(b.rows, func(r *scoreRow) bool { return r.hasCost() })
}

func (r *scoreRow) hasCost() bool {
	return slices.ContainsFunc(r.columns, func(col *column) bool { return col.hasCost() })
}

func (r *scoreRow) hasUsage() bool {
	return slices.ContainsFunc(r.columns, func(col *column) bool { return col.hasUsage() })
}

func (b *board) writeCostOverview(out *strings.Builder, labels []string) {
	unitNote := "per answer owed"
	if b.isRuns {
		unitNote = "total across compared runs"
	}
	fmt.Fprintf(out, "\n**API-equivalent cost (%s, retries included):**\n\n", unitNote)
	writeHeader(out, slices.Concat([]string{"Prompt"}, labels, []string{"Cheapest"})...)
	totals := make([]float64, len(labels))
	totalOK := make([]bool, len(labels))
	for i := range totalOK {
		totalOK[i] = true
	}
	for _, r := range b.rows {
		vals := make([]*float64, len(labels))
		for li, label := range labels {
			if i := slices.IndexFunc(r.columns, func(col *column) bool { return r.label(col) == label }); i >= 0 && r.columns[i].hasCost() {
				v := r.columns[i].metricCost(b.isRuns)
				vals[li] = &v
				totals[li] += r.columns[i].cost
			} else {
				totalOK[li] = false
			}
		}
		cells, cheapest := formatCostRow(labels, vals)
		writeCells(out, append(append([]string{r.name()}, cells...), cheapest)...)
	}
	if b.isRuns && len(b.rows) > 1 && slices.Contains(totalOK, true) {
		vals := make([]*float64, len(labels))
		for li := range labels {
			if totalOK[li] {
				v := totals[li]
				vals[li] = &v
			}
		}
		cells, cheapest := formatCostRow(labels, vals)
		writeCells(out, append(append([]string{"**Total**"}, cells...), cheapest)...)
	}
}

func (col *column) metricCost(isRuns bool) float64 {
	if isRuns || col.owed == 0 {
		return col.cost
	}
	return col.cost / float64(col.owed)
}

func formatCostRow(labels []string, vals []*float64) (cells []string, cheapest string) {
	minPos := -1.0
	minIdx, ties := -1, 0
	priced := 0
	for i, v := range vals {
		if v == nil {
			continue
		}
		priced++
		if minIdx < 0 || *v < minPos-1e-12 {
			minPos, minIdx, ties = *v, i, 1
		} else if *v <= minPos+1e-12 {
			ties++
		}
	}
	cheapest = "–"
	if priced >= 2 && minIdx >= 0 {
		if ties > 1 {
			cheapest = "level"
		} else {
			cheapest = labels[minIdx]
		}
	}
	cells = make([]string, len(labels))
	for i, v := range vals {
		if v == nil {
			cells[i] = "–"
			continue
		}
		text := formatUSD(*v)
		if priced >= 2 && minPos > 0 && *v > minPos*1.005 {
			text += fmt.Sprintf(" (%.1f×)", *v/minPos)
		}
		if priced >= 2 && ties == 1 && i == minIdx {
			text = "**" + text + "**"
		}
		cells[i] = text
	}
	return cells, cheapest
}

func formatUSD(v float64) string {
	switch {
	case v == 0:
		return "$0.00"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	case v < 1.0:
		return fmt.Sprintf("$%.3f", v)
	default:
		return fmt.Sprintf("$%.2f", v)
	}
}

func (col *column) shown() string {
	if col.owed == 0 {
		return "–"
	}
	return fmt.Sprintf("%.1f", col.score(col.weighted))
}

func (r *scoreRow) write(out *strings.Builder, isRuns bool) {
	version := ""
	if len(r.wordings) == 1 {
		version = ", " + r.versionOf(r.wordings[0])
	}
	fmt.Fprintf(out, "\n### %s%s\n\n", r.name(), version)
	showCost, showUsage := r.hasCost(), r.hasUsage()
	headers := []string{"Line-up", "Answers owed", "Heavy", "Medium", "Light", "Weighted", "Score"}
	if showCost {
		headers = append(headers, "API-eq. cost")
	}
	if showUsage {
		headers = append(headers, "Tokens/answer (in / cached / out / think)")
	}
	writeHeader(out, headers...)
	minMetric := -1.0
	pricedCols := 0
	if showCost {
		for _, col := range r.columns {
			if col.hasCost() {
				pricedCols++
				if m := col.metricCost(isRuns); minMetric < 0 || m < minMetric {
					minMetric = m
				}
			}
		}
	}
	var labels []string
	var counted, moved, undecided []*scoreFault
	for _, col := range r.columns {
		cells := []string{r.label(col), fmt.Sprint(col.owed)}
		for _, class := range step.Classes {
			cells = append(cells, fmt.Sprint(col.counts[class]))
		}
		cells = append(cells, fmt.Sprint(col.weighted), col.shown())
		if showCost {
			cells = append(cells, col.shownCost(isRuns, minMetric, pricedCols))
		}
		if showUsage {
			cells = append(cells, col.shownTokens())
		}
		writeCells(out, cells...)
		labels = append(labels, cells[0])
		for _, f := range col.faults {
			switch f.State {
			case stateCounts, stateCovered:
				counted = append(counted, f)
			case stateMoved:
				moved = append(moved, f)
			case stateUndecided:
				undecided = append(undecided, f)
			}
		}
	}
	out.WriteString("\n")
	if len(counted) == 0 {
		out.WriteString("No fault is charged to a line-up.\n")
	} else {
		r.writeFaults(out, labels, counted)
	}
	writeKinds(out, "**The prompt's own faults**: every line-up makes them on the same case in more than half of its draws, and none is charged:", r.own)
	writeKinds(out, "**Taken back**: a review found these, and both referees find that it was wrong there, so the review is charged in their place:", moved)
	writeUndecided(out, undecided)
	writeLeftOut(out, r.leftOut)
}

// writeFaults has a row for each kind, the gravest first.
func (r *scoreRow) writeFaults(out *strings.Builder, labels []string, faults []*scoreFault) {
	writeHeader(out, slices.Concat([]string{"Fault", "Class"}, labels, []string{"In"})...)
	for _, of := range byKind(faults) {
		cells := []string{fmt.Sprintf("`%s`: %s", of[0].Kind, of[0].kind.What), of[0].Class}
		for _, col := range r.columns {
			counts, covered := 0, 0
			for _, f := range col.faults {
				switch {
				case f.kind != of[0].kind:
				case f.State == stateCounts:
					counts++
				case f.State == stateCovered:
					covered++
				}
			}
			cell := fmt.Sprint(counts)
			if covered > 0 {
				cell += fmt.Sprintf(", and %d beside a fault as grave or graver", covered)
			}
			cells = append(cells, cell)
		}
		writeCells(out, append(cells, placesOf(of))...)
	}
}

// byKind groups faults, the gravest kind first.
func byKind(faults []*scoreFault) (groups [][]*scoreFault) {
	sorted := slices.Clone(faults)
	slices.SortStableFunc(sorted, func(a, b *scoreFault) int {
		if a.kind.Rank() != b.kind.Rank() {
			return a.kind.Rank() - b.kind.Rank()
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	for i, f := range sorted {
		if i == 0 || f.kind != sorted[i-1].kind {
			groups = append(groups, nil)
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], f)
	}
	return groups
}

func placesOf(faults []*scoreFault) string {
	var places []string
	for _, f := range faults {
		if at := f.unit.String(); !slices.Contains(places, at) {
			places = append(places, at)
		}
	}
	return strings.Join(places, ", ")
}

func writeKinds(out *strings.Builder, title string, faults []*scoreFault) {
	if len(faults) == 0 {
		return
	}
	fmt.Fprintf(out, "\n%s\n\n", title)
	for _, of := range byKind(faults) {
		fmt.Fprintf(out, "- `%s`: %s In %s.\n", of[0].Kind, of[0].kind.What, placesOf(of))
	}
}

// writeUndecided names no line-up: a person rules without knowing whose the answer is.
func writeUndecided(out *strings.Builder, faults []*scoreFault) {
	if len(faults) == 0 {
		return
	}
	out.WriteString("\n**Undecided**: only one of the two referees finds these. A person rules on them:\n\n")
	var named []string
	for _, f := range faults {
		if slices.Contains(named, f.Finding) {
			continue // the same answer, of another line-up or draw
		}
		named = append(named, f.Finding)
		item := "the whole answer"
		if f.Item != "" {
			item = "`" + f.Item + "`"
		}
		fmt.Fprintf(out, "- `%s`: `%s` on %s, %s, draw %d.\n", f.Finding, f.Kind, item, f.unit, f.Draw)
	}
}

func writeLeftOut(out *strings.Builder, all []leftOut) {
	if len(all) == 0 {
		return
	}
	out.WriteString("\n**Left out for every line-up:**\n\n")
	for _, one := range all {
		fmt.Fprintf(out, "- %s: %s.\n", one.what, one.why)
	}
}

func (col *column) shownCost(isRuns bool, minMetric float64, pricedCols int) string {
	if !col.hasCost() {
		return "–"
	}
	metric := col.metricCost(isRuns)
	mult := ""
	if pricedCols >= 2 && minMetric > 0 && metric > minMetric*1.005 {
		mult = fmt.Sprintf(", %.1f×", metric/minMetric)
	}
	if isRuns {
		return fmt.Sprintf("%s (%s/ans%s)", formatUSD(col.cost), formatUSD(col.cost/float64(col.owed)), mult)
	}
	return fmt.Sprintf("%s/ans (%s total%s)", formatUSD(metric), formatUSD(col.cost), mult)
}

func (col *column) shownTokens() string {
	if !col.hasUsage() {
		return "–"
	}
	n := float64(col.owed)
	roundAvg := func(total int) string {
		return formatInt(int(float64(total)/n + 0.5))
	}
	return fmt.Sprintf("%s / %s / %s / %s",
		roundAvg(col.usage.InputTokens),
		roundAvg(col.usage.CacheReadTokens),
		roundAvg(col.usage.OutputTokens),
		roundAvg(col.usage.ThinkingTokens),
	)
}

func formatInt(n int) string {
	s := fmt.Sprint(n)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}
