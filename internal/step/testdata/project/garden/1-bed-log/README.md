*This page is written by `cheapshot test --write` from the files of this folder. Change those, not this page.*

# 1-bed-log

What grows in each bed.

The notes of one walk through a garden, bed by bed.

## 1. Take out the logs of beds that are gone

A fixed rule.

- Reads: `beds`, `logs`
- Writes: `logs`

> A log leaves with its bed.

## 2. Read each bed's unread note

A model, by the prompt [read-bed](read-bed/), only when the bed has an unread note.

- Reads: `notes`, `logs`, `beds`
- Writes: `readings`

What it is given:

> A bed is read when it has an unread note, and told what it held before.

## 3. Enter the readings into the logs

A fixed rule.

- Reads: `logs`, `readings`
- Writes: `logs`

> A new reading of a plant takes the place of the old one.

## 4. Print the sheet and note what is new, changed or gone

Printed by the layout [sheet.yaml](sheet.yaml).

- Reads: `beds`, `logs`, `last_sheet`
- Writes: `sheet`

What it is given:

> Every plant is a line of its bed.

## 5. Keep the sheet for the next walk

A fixed rule.

- Reads: `sheet`
- Writes: `last_sheet`

> The next walk is compared with this sheet.
