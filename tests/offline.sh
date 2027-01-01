#!/usr/bin/env bash
# End-to-end test of the command line, on cards and saves it makes itself.
# Usage: tests/offline.sh /absolute/path/to/gcmem
set -euo pipefail

GCMEM=${1:?usage: offline.sh /absolute/path/to/gcmem}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
cd "$WORK"

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok - $*"; }
# Compare with cksum, since some Windows environments lack cmp.
same_file() { [ "$(cksum < "$1")" = "$(cksum < "$2")" ]; }
# expect_rc N COMMAND...: the command must exit with status N
expect_rc() {
	local want=$1 rc=0; shift
	"$@" >out.txt 2>err.txt </dev/null || rc=$?
	[ "$rc" = "$want" ] || fail "exit $rc, expected $want: $*"
}

# make_gci FILE NAME: a 2-block save of game GTSE, with comments at offset 0
make_gci() {
	{
		printf 'GTSE01\xff\x00%s' "$2"
		head -c $((32 - ${#2})) /dev/zero
		printf '\x00\x00\x00\x01'          # modified
		printf '\xff\xff\xff\xff'          # no image
		printf '\x00\x00\x00\x00\x04\x00'  # icons, permissions, copies
		printf '\x00\x05\x00\x02\xff\xff'  # first block, block count, unused
		printf '\x00\x00\x00\x00'          # comments offset
		printf 'Test Game'; head -c 23 /dev/zero
		printf 'Save %s' "$2"; head -c $((27 - ${#2})) /dev/zero
		head -c 16320 /dev/zero
	} > "$1"
}
make_gci alpha.gci alpha
make_gci beta.gci beta

"$GCMEM" format --size 59 card.raw >/dev/null
[ "$(wc -c < card.raw | tr -d ' ')" = 524288 ] || fail "format: wrong size"
expect_rc 1 "$GCMEM" format card.raw
expect_rc 2 "$GCMEM" format --size 60 x.raw
"$GCMEM" ls card.raw | grep -q "Blocks used: 0 / 59 (59 free)" || fail "format: card not empty"
pass format

"$GCMEM" insert card.raw alpha.gci >/dev/null
"$GCMEM" insert -s 4 card.raw beta.gci >/dev/null
"$GCMEM" ls card.raw > ls.txt
grep -q "Blocks used: 4 / 59" ls.txt || fail "insert: wrong block count"
grep -q "^   0  GTSE       2  alpha      Test Game$" ls.txt || fail "ls: alpha missing"
grep -q "^   4  GTSE       2  beta       Test Game$" ls.txt || fail "ls: beta missing"
"$GCMEM" ls -v card.raw | grep -q "Description:  Save beta" || fail "ls -v: no description"
pass "insert, ls"

# alpha2 and beta2 are the same saves with one byte of data changed.
for g in alpha beta; do
	{ head -c 9000 $g.gci; printf X; tail -c +9002 $g.gci; } > ${g}2.gci
done

# Replacing asks first; no answer means no.
cp card.raw before.raw
"$GCMEM" insert card.raw alpha.gci | grep -q "already in slot 0" || fail "insert: identical save not recognized"
expect_rc 1 "$GCMEM" insert card.raw alpha2.gci
grep -q "Slot 0 already holds 'alpha'" err.txt || fail "insert: no question"
expect_rc 1 "$GCMEM" insert -s 9 card.raw alpha.gci
grep -q "already has this save, in slot 0" err.txt || fail "insert: duplicate not refused"
expect_rc 1 "$GCMEM" insert -s 9 -o card.raw alpha.gci
same_file card.raw before.raw || fail "insert: refused, but the card changed"
echo y | "$GCMEM" insert card.raw alpha2.gci >/dev/null 2>&1 || fail "insert: yes not accepted"
"$GCMEM" insert -o card.raw alpha.gci >/dev/null || fail "insert -o failed"
pass "insert, replacing"

"$GCMEM" extract card.raw 0 >/dev/null
tail -c +65 01-GTSE-alpha.gci > got.bin
tail -c +65 alpha.gci > want.bin
same_file got.bin want.bin || fail "extract: data differs"
expect_rc 1 "$GCMEM" extract card.raw 0
"$GCMEM" extract -o card.raw 0 >/dev/null || fail "extract -o failed"
"$GCMEM" extract card.raw 4 named.gci >/dev/null && [ -f named.gci ] || fail "extract to a named file"
"$GCMEM" extract --all card.raw all >/dev/null
[ "$(ls all | wc -l | tr -d ' ')" = 2 ] || fail "extract --all: wrong number of files"
rm all/01-GTSE-alpha.gci
expect_rc 1 "$GCMEM" extract --all card.raw all
[ ! -e all/01-GTSE-alpha.gci ] || fail "extract --all: wrote files after refusing"
expect_rc 1 "$GCMEM" extract card.raw 7
expect_rc 2 "$GCMEM" extract card.raw 127
pass extract

"$GCMEM" mv card.raw 0 4 | grep -q "Swapped" || fail "mv: no swap"
"$GCMEM" mv card.raw 4 20 >/dev/null
"$GCMEM" ls card.raw | grep -q "^  20  GTSE       2  alpha" || fail "mv: alpha not in slot 20"
pass mv

"$GCMEM" rm card.raw 0 >/dev/null
"$GCMEM" ls card.raw | grep -q "Saves: 1 / 127" || fail "rm: save still there"
expect_rc 1 "$GCMEM" rm card.raw 0
pass rm

cp card.raw before.raw
"$GCMEM" defrag card.raw >/dev/null
same_file card.raw.bak before.raw || fail "defrag: backup differs"
"$GCMEM" ls -v card.raw > ls.txt
grep -q "Card blocks:  5-6$" ls.txt || fail "defrag: not packed"
"$GCMEM" defrag card.raw | grep -q "already defragmented" || fail "defrag: not stable"
cp before.raw card2.raw; touch card2.raw.bak
expect_rc 1 "$GCMEM" defrag card2.raw
same_file card2.raw before.raw || fail "defrag: changed the card without a backup"
pass defrag

"$GCMEM" inspect raw card.raw > inspect.txt
grep -q "^Health: OK$" inspect.txt || fail "inspect raw: health"
grep -q "^0x00a000-0x00dfff  data     Blocks 5-6: slot 0 'alpha', parts 1-2 of 2$" inspect.txt || fail "inspect raw: layout"
grep -qE "^ *[0-9a-f]{6}: " inspect.txt && fail "inspect raw: hex shown without -x"
[ "$(wc -l < inspect.txt)" -lt 20 ] || fail "inspect raw: overview too long"
"$GCMEM" inspect raw -x card.raw > inspect.txt
grep -q "^00a000: " inspect.txt || fail "inspect raw -x: no save data"
grep -q "^07ffe0: " inspect.txt || fail "inspect raw -x: dump doesn't reach the end"
grep -q '^\*$' inspect.txt || fail "inspect raw -x: repeated rows not collapsed"
"$GCMEM" inspect raw card.raw header > inspect.txt
grep -q "size  *4 Mbit (59 blocks for saves)" inspect.txt || fail "inspect raw header"
"$GCMEM" inspect raw card.raw dir > inspect.txt
[ "$(grep -c "update counter" inspect.txt)" = 1 ] || fail "inspect raw dir: older copy decoded"
"$GCMEM" inspect raw --all-copies card.raw dir > inspect.txt
[ "$(grep -c "update counter" inspect.txt)" = 2 ] || fail "inspect raw --all-copies"
"$GCMEM" inspect raw -s 0 card.raw > inspect.txt
grep -q "entries of blocks 5-6" inspect.txt || fail "inspect raw -s"
"$GCMEM" inspect gci alpha.gci > inspect.txt
grep -q "block count  *2$" inspect.txt || fail "inspect gci"
grep -q "Data (" inspect.txt && fail "inspect gci: data shown without -x"
"$GCMEM" inspect gci -x alpha.gci > inspect.txt
grep -q "^000000: 54 65 73 74" inspect.txt || fail "inspect gci -x"
expect_rc 2 "$GCMEM" inspect raw -s 0 --all-copies card.raw
expect_rc 2 "$GCMEM" inspect raw card.raw nonsense
expect_rc 2 "$GCMEM" inspect
expect_rc 1 "$GCMEM" inspect gci card.raw
pass inspect

# A save with a banner and a two-frame icon (RGB5A3): image offset 64, 10240 bytes.
{
	head -c 7 alpha.gci; printf '\x06'     # RGB5A3 banner, icon plays back and forth
	printf 'pics'; head -c 28 /dev/zero
	printf '\x00\x00\x00\x01\x00\x00\x00\x40\x00\x0a\x00\x0f'
	tail -c +53 alpha.gci
} > pics.gci
"$GCMEM" format --size 59 pics.raw >/dev/null
"$GCMEM" insert pics.raw alpha.gci >/dev/null
"$GCMEM" insert pics.raw pics.gci >/dev/null
"$GCMEM" export-images pics.gci img >/dev/null
[ "$(ls img | tr '\n' ' ')" = "01-GTSE-pics-banner.png 01-GTSE-pics-icon.gif " ] || fail "export-images: wrong files"
expect_rc 1 "$GCMEM" export-images -f pics.raw 1 img
[ "$(ls img | wc -l | tr -d ' ')" = 2 ] || fail "export-images: wrote files after refusing"
"$GCMEM" export-images -f -o pics.raw 1 img >/dev/null || fail "export-images -o failed"
[ "$(ls img | wc -l | tr -d ' ')" = 4 ] || fail "export-images --frames: wrong number of files"
"$GCMEM" export-images --all pics.raw img2 > out.txt
grep -q "'01-GTSE-alpha' has no pictures" out.txt || fail "export-images --all: says nothing about alpha"
same_file img/01-GTSE-pics-icon.gif img2/01-GTSE-pics-icon.gif || fail "export-images: card and GCI differ"
expect_rc 2 "$GCMEM" export-images pics.raw
expect_rc 2 "$GCMEM" export-images pics.gci 1 img
expect_rc 1 "$GCMEM" export-images --all pics.gci
pass export-images

# The pictures in pics.gci are all transparent, so make the first pixel white.
{ head -c 128 pics.gci; printf '\xff\xff'; tail -c +131 pics.gci; } > white.gci
"$GCMEM" insert -o pics.raw white.gci >/dev/null
"$GCMEM" show-images white.gci > show.txt || fail "show-images: GCI file"
grep -q "^Test Game$" show.txt || fail "show-images: no title"
grep -q "▀" show.txt || fail "show-images: no picture"
"$GCMEM" show-images pics.raw 1 > show2.txt || fail "show-images: card"
same_file show.txt show2.txt || fail "show-images: card and GCI differ"
"$GCMEM" show-images alpha.gci > out.txt
grep -q "no pictures" out.txt || fail "show-images: says nothing about missing pictures"
expect_rc 1 "$GCMEM" show-images pics.raw 5
expect_rc 2 "$GCMEM" show-images pics.raw
expect_rc 2 "$GCMEM" show-images pics.gci 1
"$GCMEM" show-images --animate white.gci > anim.txt </dev/null || fail "show-images --animate"
same_file show.txt anim.txt || fail "show-images --animate: not stills when piped"
pass show-images

# cp: src holds alpha, beta and pics; dst is larger and has its own beta.
"$GCMEM" format --size 59 src.raw >/dev/null
"$GCMEM" format --size 123 dst.raw >/dev/null
for g in alpha beta pics; do "$GCMEM" insert src.raw $g.gci >/dev/null; done
cp src.raw src.orig
"$GCMEM" cp src.raw 2 dst.raw | grep -q "Copied 'pics' to slot 0 (2 blocks)$" || fail "cp"
"$GCMEM" cp src.raw 2 dst.raw | grep -q "already in slot 0" || fail "cp: identical save not recognized"
"$GCMEM" cp -s 9 src.raw 0 dst.raw >/dev/null
"$GCMEM" extract src.raw 0 a.gci >/dev/null
"$GCMEM" extract dst.raw 9 b.gci >/dev/null
tail -c +65 a.gci > got.bin; tail -c +65 b.gci > want.bin
same_file got.bin want.bin || fail "cp: data differs"
expect_rc 1 "$GCMEM" cp -s 5 src.raw 0 dst.raw
grep -q "already has this save, in slot 9" err.txt || fail "cp: duplicate not refused"
expect_rc 1 "$GCMEM" cp src.raw 7 dst.raw
expect_rc 1 "$GCMEM" cp src.raw 0 src.raw
expect_rc 2 "$GCMEM" cp src.raw 0
expect_rc 2 "$GCMEM" cp --all -s 1 src.raw dst.raw
pass cp

# Make beta and alpha differ from the ones on src.
"$GCMEM" insert -o dst.raw beta2.gci >/dev/null
"$GCMEM" insert -o dst.raw alpha2.gci >/dev/null
cp dst.raw before.raw
expect_rc 1 "$GCMEM" cp --all src.raw dst.raw          # no answer: nothing changes
same_file dst.raw before.raw || fail "cp --all: changed the card without an answer"
printf 'n\ny\n' | "$GCMEM" cp --all src.raw dst.raw > out.txt 2>/dev/null || fail "cp --all failed"
grep -q "^Copied 1 save to 'dst.raw'; 1 already there with the same contents; 1 not replaced$" out.txt || fail "cp --all: summary"
grep -q "Copied 'beta' to slot 1 (2 blocks), replacing 'beta'" out.txt || fail "cp --all: beta not replaced"
"$GCMEM" cp --all -o src.raw dst.raw | grep -q "^Copied 1 save" || fail "cp --all -o"
"$GCMEM" cp --all src.raw dst.raw | grep -q "^Copied 0 saves.*; 3 already there" || fail "cp --all: not repeatable"
"$GCMEM" inspect raw dst.raw | grep "^Health: OK$" >/dev/null || fail "cp: card damaged"
same_file src.raw src.orig || fail "cp: changed the source card"

# Saves that don't all fit: 28 fill 56 of 59 blocks, so only one more has room.
"$GCMEM" format --size 59 full.raw >/dev/null
for i in $(seq 28); do make_gci fill.gci "f$i"; "$GCMEM" insert full.raw fill.gci >/dev/null; done
cp full.raw before.raw
expect_rc 1 "$GCMEM" cp --all src.raw full.raw
grep -q "nothing copied: not enough free blocks on 'full.raw' (the saves need 6; the card has 3)" err.txt || fail "cp --all: no space"
same_file full.raw before.raw || fail "cp --all: partly copied"
pass "cp --all"

# insert with several files
"$GCMEM" format --size 59 many.raw >/dev/null
"$GCMEM" insert many.raw alpha.gci beta.gci pics.gci > out.txt || fail "insert, several files"
grep -q "^Imported 3 saves to 'many.raw'$" out.txt || fail "insert, several files: summary"
"$GCMEM" ls many.raw > ls.txt
grep -q "^   0 .* alpha " ls.txt && grep -q "^   2 .* pics" ls.txt || fail "insert, several files: slots"
cp many.raw before.raw
expect_rc 1 "$GCMEM" insert many.raw alpha2.gci beta2.gci
expect_rc 1 "$GCMEM" insert -o many.raw alpha2.gci missing.gci src.raw
grep -q "missing.gci" err.txt && grep -q "src.raw" err.txt || fail "insert, several files: bad files not all listed"
expect_rc 1 "$GCMEM" insert -o many.raw alpha.gci alpha2.gci
grep -q "'alpha.gci' and 'alpha2.gci' are the same save" err.txt || fail "insert: same save twice"
expect_rc 1 "$GCMEM" insert full.raw alpha.gci beta.gci
grep -q "nothing imported: not enough free blocks" err.txt || fail "insert, several files: no space"
expect_rc 2 "$GCMEM" insert -s 3 many.raw alpha.gci beta.gci
same_file many.raw before.raw || fail "insert, several files: refused, but the card changed"
printf 'n\ny\n' | "$GCMEM" insert many.raw alpha2.gci beta2.gci pics.gci > out.txt 2>/dev/null || fail "insert, several files: answers"
grep -q "^Imported 1 save to 'many.raw'; 1 already there with the same contents; 1 not replaced$" out.txt || fail "insert, several files: answers"
# Quoted, so that gcmem expands the pattern, as it must on Windows.
mkdir globs; cp alpha.gci beta.gci globs/
"$GCMEM" format --size 59 glob.raw >/dev/null
"$GCMEM" insert glob.raw 'globs/*.gci' | grep -q "^Imported 2 saves" || fail "insert: pattern not expanded"
pass "insert, several files"

# A damaged card can be read but not modified.
printf '\x00' | dd of=card.raw bs=1 seek=100 conv=notrunc 2>/dev/null
"$GCMEM" extract -o card.raw 0 >/dev/null 2>&1 || fail "damaged card: extract failed"
expect_rc 1 "$GCMEM" rm card.raw 0
grep -q "header's checksums are wrong" err.txt || fail "damaged card: no reason given"
expect_rc 1 "$GCMEM" cp src.raw 0 card.raw
expect_rc 1 "$GCMEM" inspect raw card.raw
grep -q "^Health: damaged" out.txt || fail "damaged card: inspect says it is healthy"
expect_rc 1 "$GCMEM" ls alpha.gci
expect_rc 2 "$GCMEM" nonsense
pass "damaged card"

# repair: card.raw has a wrong header checksum.
"$GCMEM" ls card.raw > out.txt 2>/dev/null
grep -q "run: gcmem repair card.raw" out.txt || fail "repair: ls doesn't suggest it"
rm -f card.raw.bak; cp card.raw before.raw
expect_rc 1 "$GCMEM" repair card.raw                   # no answer: nothing changes
same_file card.raw before.raw || fail "repair: changed the card without an answer"
[ ! -e card.raw.bak ] || fail "repair: made a backup without an answer"
touch card.raw.bak
expect_rc 1 "$GCMEM" repair -y card.raw
grep -q "already exists" err.txt || fail "repair: existing backup"
same_file card.raw before.raw || fail "repair: changed the card without a backup"
rm card.raw.bak
echo y | "$GCMEM" repair card.raw > out.txt 2>/dev/null || fail "repair failed"
grep -q "header: checksums recalculated" out.txt || fail "repair: not reported"
same_file card.raw.bak before.raw || fail "repair: backup differs"
"$GCMEM" inspect raw card.raw > out.txt || fail "repair: still damaged"
grep -q "^Health: OK$" out.txt || fail "repair: still damaged"
"$GCMEM" repair card.raw | grep -q "needs no repair" || fail "repair: healthy card"

# Put the older block table over the newer one: the last save's blocks are lost.
"$GCMEM" format --size 59 lost.raw >/dev/null
"$GCMEM" insert lost.raw alpha.gci >/dev/null
cp lost.raw older.raw
"$GCMEM" insert lost.raw beta.gci >/dev/null
dd if=older.raw of=lost.raw bs=8192 skip=3 seek=3 count=2 conv=notrunc 2>/dev/null
"$GCMEM" repair -y lost.raw > out.txt || fail "repair: lost save"
grep -q "LOST" out.txt && grep -q "slot 1 'beta'" out.txt || fail "repair: lost save not listed"
"$GCMEM" extract lost.raw 0 kept.gci >/dev/null
tail -c +65 alpha.gci > want.bin; tail -c +65 kept.gci > got.bin
same_file got.bin want.bin || fail "repair: the other save changed"

# With no directory at all, nothing can be done.
dd if=/dev/zero of=lost.raw bs=8192 seek=1 count=2 conv=notrunc 2>/dev/null
cp lost.raw before.raw
expect_rc 1 "$GCMEM" repair -y lost.raw
same_file lost.raw before.raw || fail "repair: refused, but the card changed"
expect_rc 2 "$GCMEM" repair
pass repair

echo "All tests passed."
