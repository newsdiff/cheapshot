#!/bin/bash
set -euo pipefail

# Compare models on a chess puzzle pipeline.
# Each model generates, rates, and solves puzzles independently.
#
# Usage:
#   CHEAPSHOT=../cheapshot ./chess-compare.sh qwen-local gemma-local
#   ./chess-compare.sh qwen-local gemma-local --count 5 --strip-thinking

CHEAPSHOT="${CHEAPSHOT:-cheapshot}"

usage() {
  echo "Usage: $0 <provider1> <provider2> [provider3...] [--count N] [--strip-thinking]"
  exit 1
}

[ $# -lt 2 ] && usage

PROVIDERS=()
COUNT=5
STRIP=""

while [ $# -gt 0 ]; do
  case "$1" in
    --count)          COUNT="$2"; shift 2 ;;
    --strip-thinking) STRIP="--strip-thinking"; shift ;;
    --*)              echo "Unknown option: $1"; usage ;;
    *)                PROVIDERS+=("$1"); shift ;;
  esac
done

[ ${#PROVIDERS[@]} -lt 2 ] && { echo "Error: need at least 2 providers"; exit 1; }

OUTDIR="$(mktemp -d)"

PROMPTS="$OUTDIR/prompts.txt"
seq "$COUNT" | xargs -I{} echo "Create a unique chess puzzle #{}. Provide: 1) FEN position 2) Difficulty 1-5 3) Theme (fork/pin/skewer/mate/etc) 4) Solution in algebraic notation. Format as JSON." > "$PROMPTS"

echo "Chess puzzle comparison: ${#PROVIDERS[@]} models, $COUNT puzzles each"
echo "Output: $OUTDIR"
echo ""

for PROV in "${PROVIDERS[@]}"; do
  echo "=========================================="
  echo "  $PROV"
  echo "=========================================="
  DIR="$OUTDIR/$PROV"
  mkdir -p "$DIR"

  echo ""
  echo "--- Step 1: Generate puzzles ---"
  $CHEAPSHOT prepare -p "$PROV" \
    -s 'You create chess puzzles. Always respond with valid JSON: {"fen": "...", "difficulty": N, "theme": "...", "solution": "..."}' \
    --extra-body 'chat_template_kwargs={"enable_thinking":false}' \
    --max-tokens 500 \
    < "$PROMPTS" \
    | $CHEAPSHOT run -p "$PROV" -i - -o "$DIR/puzzles.jsonl" 2>&1

  echo ""
  echo "--- Step 2: Rate puzzles ---"
  $CHEAPSHOT extract --with-id $STRIP -i "$DIR/puzzles.jsonl" \
    | $CHEAPSHOT prepare -p "$PROV" \
        -s "Rate this chess puzzle for creativity and instructional value. Respond with JSON: {\"score\": N, \"reason\": \"...\"}" \
        --extra-body 'chat_template_kwargs={"enable_thinking":false}' \
        --max-tokens 200 \
    | $CHEAPSHOT run -p "$PROV" -i - -o "$DIR/ratings.jsonl" 2>&1

  echo ""
  echo "--- Step 3: Solve puzzles ---"
  $CHEAPSHOT extract --with-id $STRIP -i "$DIR/puzzles.jsonl" \
    | $CHEAPSHOT prepare -p "$PROV" \
        -s "You are a chess grandmaster. Analyze the position and find the best move. Be concise." \
        --extra-body 'chat_template_kwargs={"enable_thinking":false}' \
        --max-tokens 300 \
    | $CHEAPSHOT run -p "$PROV" -i - -o "$DIR/solutions.jsonl" 2>&1

  echo ""
done

# Summary
echo ""
echo "=========================================="
echo "  Summary"
echo "=========================================="
echo ""

printf "%-20s %6s %6s %6s %8s %8s %8s\n" \
  "Provider" "Gen_s" "Rate_s" "Sol_s" "Gen_tok" "Rate_tok" "Sol_tok"
printf "%-20s %6s %6s %6s %8s %8s %8s\n" \
  "--------" "-----" "------" "-----" "-------" "--------" "-------"

for PROV in "${PROVIDERS[@]}"; do
  DIR="$OUTDIR/$PROV"
  python3 -c "
import json

def stats(path):
    lines = [json.loads(l) for l in open(path) if l.strip()]
    meta_lines = []
    for l in lines:
        resp = l.get('response', {}).get('body', {})
        usage = resp.get('usage', {})
        lat = l.get('latency_ms', 0)
        meta_lines.append({'out': usage.get('completion_tokens', 0), 'lat': lat})
    total_lat = sum(m['lat'] for m in meta_lines) / 1000
    total_tok = sum(m['out'] for m in meta_lines)
    return total_lat, total_tok

gl, gt = stats('$DIR/puzzles.jsonl')
rl, rt = stats('$DIR/ratings.jsonl')
sl, st = stats('$DIR/solutions.jsonl')
print(f\"{'$PROV':<20s} {gl:>5.1f}s {rl:>5.1f}s {sl:>5.1f}s {gt:>8d} {rt:>8d} {st:>8d}\")
" 2>/dev/null || echo "$PROV: stats failed"
done

echo ""

# Show sample puzzles side by side
echo "=== Sample puzzles (first 2) ==="
echo ""
for PROV in "${PROVIDERS[@]}"; do
  DIR="$OUTDIR/$PROV"
  echo "--- $PROV ---"
  $CHEAPSHOT extract $STRIP -i "$DIR/puzzles.jsonl" 2>/dev/null | head -2 | while read -r line; do
    echo "  $(echo "$line" | cut -c1-120)"
  done
  echo ""
done

echo "Full results: $OUTDIR/<provider>/{puzzles,ratings,solutions}.jsonl"
