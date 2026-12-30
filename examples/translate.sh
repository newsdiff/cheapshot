#!/bin/bash
set -euo pipefail

# Two-stage translation pipeline:
# Stage 1: Bulk translate with Haiku (cheap workhorse)
# Stage 2: QA/enhance with Sonnet (smart editor)
# Both go through the batch API.

CHEAPSHOT="${CHEAPSHOT:-cheapshot}"
OUTDIR="$(mktemp -d)"
echo "Output: $OUTDIR"

cat > "$OUTDIR/strings.txt" << 'EOF'
Welcome to our platform
Your order has been confirmed
Please enter your email address
Something went wrong. Please try again.
Your session has expired
EOF

echo "=== Stage 1: Translate with Haiku ==="
$CHEAPSHOT prepare -p anthropic \
  -m claude-haiku-4-5-20251001 \
  --max-tokens 256 \
  -s "Translate to French. Output ONLY the translation, nothing else." \
  < "$OUTDIR/strings.txt" \
  | $CHEAPSHOT run -p anthropic -i - -o "$OUTDIR/draft-fr.jsonl"

echo ""
echo "=== Stage 2: Review with Sonnet ==="
$CHEAPSHOT extract --with-id -i "$OUTDIR/draft-fr.jsonl" \
  | jq -c --rawfile src "$OUTDIR/strings.txt" '($src | split("\n") | map(select(test("\\S")))) as $lines
      | {id, original: $lines[(.id | ltrimstr("line-") | tonumber) - 1], draft: .text}' \
  | $CHEAPSHOT prepare -p anthropic \
      -m claude-sonnet-4-6 \
      --max-tokens 256 \
      -s "Review this English-to-French translation. Fix errors, improve naturalness. Output ONLY the final French translation." \
      -t 'Original: {{.original}}\nDraft: {{.draft}}' \
  | $CHEAPSHOT run -p anthropic -i - -o "$OUTDIR/final-fr.jsonl"

echo ""
echo "=== Results ==="
$CHEAPSHOT extract -i "$OUTDIR/final-fr.jsonl"
