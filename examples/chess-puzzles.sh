#!/bin/bash
set -euo pipefail

# Chess puzzle showdown: OpenAI generates, Anthropic rates, both solve.
# Every request goes through the batch APIs.

CHEAPSHOT="${CHEAPSHOT:-cheapshot}"
OUTDIR="$(mktemp -d)"
echo "Output: $OUTDIR"

echo "=== Step 1: Generate 10 chess puzzles (OpenAI) ==="
seq 10 | xargs -I{} echo "Create a unique chess puzzle #{}. Provide: 1) FEN position 2) Difficulty 1-5 3) Theme (fork/pin/skewer/mate/etc) 4) Solution in algebraic notation. Format as JSON." \
  | $CHEAPSHOT prepare -p openai -m gpt-4.1-nano \
      -s 'You create chess puzzles. Always respond with valid JSON: {"fen": "...", "difficulty": N, "theme": "...", "solution": "..."}' \
  | $CHEAPSHOT run -p openai -i - -o "$OUTDIR/puzzles.jsonl"

echo ""
echo "=== Step 2: Rate creativity (Anthropic judges OpenAI) ==="
$CHEAPSHOT extract --with-id -i "$OUTDIR/puzzles.jsonl" \
  | $CHEAPSHOT prepare -p anthropic -m claude-haiku-4-5-20251001 --max-tokens 200 \
      -s "Rate this chess puzzle for creativity and instructional value. Format: SCORE/10 | One sentence reason." \
  | $CHEAPSHOT run -p anthropic -i - -o "$OUTDIR/ratings.jsonl"

echo ""
echo "=== Step 3: Solve puzzles (Anthropic) ==="
$CHEAPSHOT extract --with-id -i "$OUTDIR/puzzles.jsonl" \
  | $CHEAPSHOT prepare -p anthropic -m claude-haiku-4-5-20251001 --max-tokens 500 \
      -s "You are a chess grandmaster. Analyze the position and find the best continuation. Explain your reasoning." \
  | $CHEAPSHOT run -p anthropic -i - -o "$OUTDIR/solutions.jsonl"

echo ""
echo "=== Results ==="
echo "Puzzles generated: $(wc -l < "$OUTDIR/puzzles.jsonl")"
echo ""
echo "Ratings:"
$CHEAPSHOT extract -i "$OUTDIR/ratings.jsonl" | head -10
echo ""
echo "Solutions:"
$CHEAPSHOT extract -i "$OUTDIR/solutions.jsonl" | head -20
