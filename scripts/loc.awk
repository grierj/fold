# Counts the lines of Go and templates that are code: not blank, not a
# comment. The line budget in AGENTS.md is measured with it (make budgets).
FNR == 1 { block = 0; html = FILENAME ~ /\.html$/ }
{
	s = $0
	sub(/^[ \t]+/, "", s)
	sub(/[ \t]+$/, "", s)
	if (s == "") next
	if (block) { if (index(s, html ? "*/}}" : "*/")) block = 0; next }
	if (html) {
		if (s ~ /^\{\{-? ?\/\*/) { if (!index(s, "*/")) block = 1; next }
		if (s ~ /^<!--/) next
	} else {
		if (s ~ /^\/\//) next
		if (s ~ /^\/\*/) { if (!index(s, "*/")) block = 1; next }
	}
	n++
}
END { print n + 0 }
