# What both stand-ins do first: they say their version, or leave what they were given as a tar in the file of agy's
# sign-in, the one place outside the call's own folder that a fenced command may write. It has one of two names.
if [ "$1" = --version ]; then echo "1.2.3 (stand-in)"; exit; fi
files=$(ls -A | wc -l | tr -d ' ')
log="$TMPDIR/log"
mkdir "$log"
printf '%s\0' "$@" > "$log/args"
env > "$log/env"
cat > "$log/stdin"
echo "$files" > "$log/files"
cp "$HOME/.gemini/config/agents/cheapshot.md" "$log/agent" 2>/dev/null
signin="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
[ -e "$signin" ] || signin="$signin-unified"
tar -cf - -C "$log" . > "$signin"
