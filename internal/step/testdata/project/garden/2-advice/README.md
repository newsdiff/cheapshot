*This page is written by `cheapshot test --write` from the files of this folder. Change those, not this page.*

# 2-advice

What to do in the garden today.

## 1. Ask for advice when the sheet has changed

A model, by the prompt [advise](advise/), only when a line of the sheet is new, changed or gone.

- Reads: `sheet`
- Writes: `answer`

What it is given:

> Advice is asked for when a line is new, changed or gone.

The model's answer is held to these fixed rules:

> The advice is one sentence.

## 2. Tidy the advice

A fixed rule.

- Reads: `answer`
- Writes: `advice`

> No advice is a rule of the garden too.
