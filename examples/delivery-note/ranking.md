*This page is written by `cheapshot rank` from stored answers, never edited by hand.*

# delivery-note: ranking

One table per form, one row per profile.

**How to read it.**

- A case passes in a draw when every row of its key holds; a draw that ends without a kept answer fails it. `Cases passed` counts the cases that pass in more than half of the draws; the spread is the lowest and the highest count of cases passed in one draw.
- With a few dozen cases a gap of one or two is no difference, so no page names a best profile. The default is the profile that the default line-up gives the prompt in that form. Against it a profile **holds** when its spread overlaps the default's or lies above it, and **falls short** when its best draw is below the default's worst; `not known` while the default has not been run on the same form, prompt version and pack version.
- `Key rows held` counts the key rows of the pack that hold in more than half of the draws. `Accepted without a retry` counts first tries kept, of cases times draws. `Recorded faults` counts, over the kept answers of all draws, each check that failed and only stores its fault: one per check and answer. A recorded fault fails no case.
- `Median time` is over every call. `Settings` is what the line-up file adds to every request of the profile; an answer given under other settings is another answer.
- Every figure is of the present version of the prompt and of its test cases. `not yet run`: a line-up gives the form this profile, and the store lacks its answer to at least one of its cases and draws. `left out`: the rule `raw_articles` of the line-up file refuses the profile this prompt's input on real data. A profile that no line-up gives the form is shown when the store holds all its answers.

## Form: new — prompt version 1 (`32c88d77`), invented pack of 2 cases (`b46f32ae`)

| Profile | Settings | Line-ups | Model asked for | Model reported | Maker | Draws | Cases passed | Spread | Against the default | Accepted without a retry | Recorded faults | Key rows held | Median time | Run on |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| careful | – | claude | claude-haiku-4-5-20251001 | claude-haiku-4-5-20251001 | anthropic | 1 | 1 of 2 | 1–1 | the default | 2 of 2 | 0 | 5 of 6 | 9 s | 2026-12-25 |
| hosted | – | hosted | gpt-4.1-nano | – | openai | – | not yet run | – | – | – | – | – | – | – |
| local | – | local | llama3:8b-instruct | – | meta | – | not yet run | – | – | – | – | – | – | – |

**Tier: extraction.** Default by `lineup.yaml`: careful. Profiles that hold beside it: none ranked yet. Holds on another maker's model: not known, no other maker's model has been run on this form.

**Cases a profile fails** in one draw or more:

| Case | Draws passed |
|---|---|
| line-not-named | careful 0 of 1 |
