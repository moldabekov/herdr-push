#!/bin/sh
# Prints the section of CHANGELOG.md for a tag: the lines after "## <tag>" up
# to the next "## ", from its first line that is not blank. They are the notes
# of the release, see RELEASING.md.
#
#   sh scripts/notes.sh v0.2.0
set -eu

[ $# -eq 1 ] || { echo "usage: $0 TAG" >&2; exit 2; }
changelog=${CHANGELOG:-CHANGELOG.md}
notes=$(awk -v head="## $1" '$0 == head {on = 1; next} on && /^## / {exit} on' "$changelog" | sed '/./,$!d')
if [ -z "$notes" ]; then
	echo "notes.sh: $changelog has no section \"## $1\"" >&2
	exit 1
fi
printf '%s\n' "$notes"
