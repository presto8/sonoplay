package main

import (
	"flag"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// intsEqual compares two int slices by content, treating nil and an
// empty-but-non-nil slice as equal (several functions under test return
// one or the other depending on code path, which isn't semantically
// meaningful for callers).
func intsEqual(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestTrackFileName(t *testing.T) {
	cases := []struct {
		name string
		uri  string
		want string
	}{
		{
			name: "plain path",
			uri:  "/music/songs/red.mp3",
			want: "red.mp3",
		},
		{
			name: "url with encoded spaces",
			uri:  "http://host/Amazing%20Grace.mp3",
			want: "Amazing Grace.mp3",
		},
		{
			name: "no slash at all",
			uri:  "red.mp3",
			want: "red.mp3",
		},
		{
			name: "trailing slash yields empty name",
			uri:  "/music/songs/",
			want: "",
		},
		{
			name: "invalid percent-encoding falls back to raw segment",
			uri:  "/music/badname%zz.mp3",
			want: "badname%zz.mp3",
		},
		{
			name: "empty string",
			uri:  "",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := trackFileName(c.uri)
			if got != c.want {
				t.Errorf("trackFileName(%q) = %q, want %q", c.uri, got, c.want)
			}
		})
	}
}

func TestTrackMatches(t *testing.T) {
	cases := []struct {
		name  string
		track queueTrack
		words []string
		want  bool
	}{
		{
			name:  "single word matches title",
			track: queueTrack{Title: "Amazing Grace"},
			words: []string{"amazing"},
			want:  true,
		},
		{
			name:  "single word matches artist",
			track: queueTrack{Title: "Song", Artist: "John Newton"},
			words: []string{"newton"},
			want:  true,
		},
		{
			name:  "single word matches album",
			track: queueTrack{Title: "Song", Album: "Olney Hymns"},
			words: []string{"olney"},
			want:  true,
		},
		{
			name:  "single word matches only file name",
			track: queueTrack{URI: "http://host/Amazing%20Grace.mp3"},
			words: []string{"grace"},
			want:  true,
		},
		{
			name: "multiple words must all match (AND), across different fields",
			track: queueTrack{
				Title:  "Amazing Grace",
				Artist: "John Newton",
				Album:  "Olney Hymns",
			},
			words: []string{"amazing", "newton", "olney"},
			want:  true,
		},
		{
			name: "multiple words where one is missing fails",
			track: queueTrack{
				Title:  "Amazing Grace",
				Artist: "John Newton",
			},
			words: []string{"amazing", "nonexistent"},
			want:  false,
		},
		{
			name:  "case-insensitive match",
			track: queueTrack{Title: "AMAZING GRACE"},
			words: []string{"amazing grace"},
			want:  true,
		},
		{
			name:  "word matching nothing",
			track: queueTrack{Title: "Amazing Grace", Artist: "John Newton", Album: "Olney Hymns"},
			words: []string{"nonexistent"},
			want:  false,
		},
		{
			name:  "empty words slice always returns false",
			track: queueTrack{Title: "Amazing Grace"},
			words: []string{},
			want:  false,
		},
		{
			name:  "nil words slice always returns false",
			track: queueTrack{Title: "Amazing Grace"},
			words: nil,
			want:  false,
		},
		{
			name: "a single word does NOT span two fields across the NUL separator",
			// Title ends with "ama" and Artist starts with "zing"; the
			// haystack joins fields with "\x00", so "amazing" as a
			// whole is never a contiguous substring even though the
			// two halves are adjacent fields.
			track: queueTrack{Title: "Song ama", Artist: "zing Jam"},
			words: []string{"amazing"},
			want:  false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := trackMatches(c.track, c.words)
			if got != c.want {
				t.Errorf("trackMatches(%+v, %v) = %v, want %v", c.track, c.words, got, c.want)
			}
		})
	}
}

func TestMatchQueue(t *testing.T) {
	tracks := []queueTrack{
		{Title: "Amazing Grace", Artist: "Traditional"},
		{Title: "Beta Song", Artist: "Some Band"},
		{Title: "Gamma Song", Artist: "Amazing Choir"},
		{Title: "Delta Song", Artist: "Other Band"},
	}

	cases := []struct {
		name   string
		tracks []queueTrack
		words  []string
		want   []int
	}{
		{
			name:   "no matches on empty tracks",
			tracks: nil,
			words:  []string{"anything"},
			want:   nil,
		},
		{
			name:   "no matches in non-empty tracks",
			tracks: tracks,
			words:  []string{"nonexistent"},
			want:   nil,
		},
		{
			name:   "one match",
			tracks: tracks,
			words:  []string{"beta"},
			want:   []int{2},
		},
		{
			name:   "multiple matches preserving order",
			tracks: tracks,
			words:  []string{"amazing"},
			want:   []int{1, 3},
		},
		{
			name:   "matches against larger slice with only some matching",
			tracks: tracks,
			words:  []string{"song"},
			want:   []int{2, 3, 4},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := matchQueue(c.tracks, c.words)
			if !intsEqual(got, c.want) {
				t.Errorf("matchQueue(%v, %v) = %v, want %v", c.tracks, c.words, got, c.want)
			}
		})
	}
}

func TestResolveSelectors(t *testing.T) {
	tracks := []queueTrack{
		{Title: "Alpha Song", Artist: "Artist One"},    // 1
		{Title: "Beta Song", Artist: "Artist Two"},     // 2
		{Title: "Gamma Alpha", Artist: "Artist Three"}, // 3
		{Title: "Delta Song", Artist: "Artist Four"},   // 4
		{Title: "Epsilon Song", Artist: "Artist Five"}, // 5
	}

	t.Run("single number selector", func(t *testing.T) {
		pos, hits, err := resolveSelectors([]string{"3"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{3}) {
			t.Errorf("positions = %v, want [3]", pos)
		}
		if len(hits) != 0 {
			t.Errorf("patternHits = %v, want none", hits)
		}
	})

	t.Run("range with dash form", func(t *testing.T) {
		pos, _, err := resolveSelectors([]string{"2-4"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{2, 3, 4}) {
			t.Errorf("positions = %v, want [2 3 4]", pos)
		}
	})

	t.Run("range with dotdot form", func(t *testing.T) {
		pos, _, err := resolveSelectors([]string{"2..4"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{2, 3, 4}) {
			t.Errorf("positions = %v, want [2 3 4]", pos)
		}
	})

	t.Run("open-ended range to end of queue", func(t *testing.T) {
		pos, _, err := resolveSelectors([]string{"4-"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{4, 5}) {
			t.Errorf("positions = %v, want [4 5]", pos)
		}
	})

	t.Run("pattern selector matching exactly one track", func(t *testing.T) {
		pos, hits, err := resolveSelectors([]string{"@beta"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{2}) {
			t.Errorf("positions = %v, want [2]", pos)
		}
		if len(hits) != 1 || hits[0].pattern != "@beta" || !intsEqual(hits[0].positions, []int{2}) {
			t.Errorf("patternHits = %+v, want one hit for %q matching [2]", hits, "@beta")
		}
	})

	t.Run("pattern selector matching several tracks records all in patternHits", func(t *testing.T) {
		pos, hits, err := resolveSelectors([]string{"@song"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantPos := []int{1, 2, 4, 5}
		if !intsEqual(pos, wantPos) {
			t.Errorf("positions = %v, want %v", pos, wantPos)
		}
		if len(hits) != 1 || hits[0].pattern != "@song" || !intsEqual(hits[0].positions, wantPos) {
			t.Errorf("patternHits = %+v, want one hit for %q matching %v", hits, "@song", wantPos)
		}
	})

	t.Run("mixing number and pattern selectors dedups and sorts", func(t *testing.T) {
		// "3" overlaps with "@alpha" (which matches 1 and 3); final
		// result should be deduped and sorted ascending.
		pos, hits, err := resolveSelectors([]string{"3", "@alpha"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantPos := []int{1, 3}
		if !intsEqual(pos, wantPos) {
			t.Errorf("positions = %v, want %v", pos, wantPos)
		}
		if len(hits) != 1 || hits[0].pattern != "@alpha" || !intsEqual(hits[0].positions, []int{1, 3}) {
			t.Errorf("patternHits = %+v, want one hit for %q matching [1 3]", hits, "@alpha")
		}
	})

	t.Run("out of range number selector is an error", func(t *testing.T) {
		_, _, err := resolveSelectors([]string{"99"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("invalid range syntax is an error", func(t *testing.T) {
		_, _, err := resolveSelectors([]string{"not-a-number"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("start greater than end is an error", func(t *testing.T) {
		_, _, err := resolveSelectors([]string{"4-2"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("pattern matching no tracks is an error", func(t *testing.T) {
		_, _, err := resolveSelectors([]string{"@nonexistent"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("multiple @ selectors narrow the search (AND), not search separately (OR)", func(t *testing.T) {
		// "@song" alone matches [1 2 4 5]; "@alpha" alone matches [1 3].
		// Combined, only track 1 ("Alpha Song") contains both words, so
		// "@song @alpha" must narrow to [1], not union to [1 2 3 4 5].
		pos, hits, err := resolveSelectors([]string{"@song", "@alpha"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{1}) {
			t.Errorf("positions = %v, want [1]", pos)
		}
		if len(hits) != 1 || hits[0].pattern != "@song @alpha" || !intsEqual(hits[0].positions, []int{1}) {
			t.Errorf("patternHits = %+v, want one combined hit for %q matching [1]", hits, "@song @alpha")
		}
	})

	t.Run("multiple @ selectors give the same result as one combined pattern", func(t *testing.T) {
		separate, _, err := resolveSelectors([]string{"@song", "@alpha"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		combined, _, err := resolveSelectors([]string{"@song alpha"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(separate, combined) {
			t.Errorf("resolveSelectors([@song, @alpha]) = %v, want same as resolveSelectors([@song alpha]) = %v", separate, combined)
		}
	})

	t.Run("multiple @ selectors with no combined match is an error", func(t *testing.T) {
		// "@song" alone matches several tracks, but none of them also
		// contain "nonexistent", so the combined (AND) search matches
		// nothing - this must still be an error, not an empty result.
		_, _, err := resolveSelectors([]string{"@song", "@nonexistent"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("a number plus multiple @ selectors unions the number with the combined search", func(t *testing.T) {
		// "@song @alpha" narrows to [1]; "2" is unrelated and simply
		// added on top (numbers/ranges union, they don't narrow).
		pos, hits, err := resolveSelectors([]string{"2", "@song", "@alpha"}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intsEqual(pos, []int{1, 2}) {
			t.Errorf("positions = %v, want [1 2]", pos)
		}
		if len(hits) != 1 || hits[0].pattern != "@song @alpha" {
			t.Errorf("patternHits = %+v, want one combined hit for %q", hits, "@song @alpha")
		}
	})

	t.Run("bare @ with nothing after it is an error", func(t *testing.T) {
		_, _, err := resolveSelectors([]string{"@"}, tracks)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
	})

	t.Run("empty args slice yields empty positions and nil error", func(t *testing.T) {
		pos, hits, err := resolveSelectors([]string{}, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(pos) != 0 {
			t.Errorf("positions = %v, want empty", pos)
		}
		if len(hits) != 0 {
			t.Errorf("patternHits = %v, want empty", hits)
		}
	})

	t.Run("nil args slice yields empty positions and nil error", func(t *testing.T) {
		pos, hits, err := resolveSelectors(nil, tracks)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(pos) != 0 {
			t.Errorf("positions = %v, want empty", pos)
		}
		if len(hits) != 0 {
			t.Errorf("patternHits = %v, want empty", hits)
		}
	})
}

func TestClassifyPlayArgs(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantSelector bool
		wantMixed    bool
	}{
		{"empty args", nil, false, false},
		{"single plain number", []string{"3"}, true, false},
		{"single @pattern", []string{"@foo"}, true, false},
		{"multiple @patterns only", []string{"@foo", "@bar"}, true, false},
		{"multiple plain numbers only", []string{"3", "7"}, true, false},
		{"number combined with @patterns", []string{"3", "@foo", "@bar"}, true, false},
		{"single file (no @, not a number)", []string{"song.mp3"}, false, false},
		{"multiple files, no @", []string{"song.mp3", "other.mp3"}, false, false},
		{"number plus file, no @ - unchanged pre-existing behavior", []string{"3", "song.mp3"}, false, false},
		{"@pattern mixed with a file is an error", []string{"@foo", "song.mp3"}, false, true},
		{"@pattern mixed with a URL is an error", []string{"@foo", "http://host/song.mp3"}, false, true},
		{"@pattern, a number, and a file: still an error", []string{"@foo", "3", "song.mp3"}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			selector, mixed := classifyPlayArgs(c.args)
			if selector != c.wantSelector || mixed != c.wantMixed {
				t.Errorf("classifyPlayArgs(%v) = (selector=%v, mixed=%v), want (selector=%v, mixed=%v)",
					c.args, selector, mixed, c.wantSelector, c.wantMixed)
			}
		})
	}
}

// newTestFlagSet builds a flag.FlagSet with a representative mix of flag
// kinds (a string flag with a long and short name sharing one variable,
// like --yes/-y elsewhere in this codebase, and a plain bool flag) for
// reorderArgsForFlags / extractHistorySelector tests to exercise against.
func newTestFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("ip", "", "ip")
	fs.String("db", "", "db")
	var yes bool
	fs.BoolVar(&yes, "yes", false, "yes")
	fs.BoolVar(&yes, "y", false, "yes")
	fs.Bool("now", false, "now")
	return fs
}

func TestReorderArgsForFlags(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"empty", nil, nil},
		{"no flags", []string{"foo", "bar"}, []string{"foo", "bar"}},
		{"flags already in front, unchanged", []string{"--ip", "1.2.3.4", "--now", "foo"}, []string{"--ip", "1.2.3.4", "--now", "foo"}},
		{"trailing bool flag moves to front", []string{"foo", "--now"}, []string{"--now", "foo"}},
		{"trailing value flag (separate value) moves to front with its value", []string{"foo", "--ip", "1.2.3.4"}, []string{"--ip", "1.2.3.4", "foo"}},
		{"trailing value flag (inline =) moves to front", []string{"foo", "--ip=1.2.3.4"}, []string{"--ip=1.2.3.4", "foo"}},
		{"short bool alias moves to front", []string{"foo", "-y"}, []string{"-y", "foo"}},
		{"single-dash form of a long flag moves to front", []string{"foo", "-now"}, []string{"-now", "foo"}},
		{"interspersed flags and positionals reorder, preserving each group's relative order", []string{"foo", "--now", "bar", "--ip", "1.2.3.4", "baz"}, []string{"--now", "--ip", "1.2.3.4", "foo", "bar", "baz"}},
		{"unrecognized flag stops reordering, rest untouched", []string{"foo", "-weird", "--now"}, []string{"foo", "-weird", "--now"}},
		{"unrecognized flag as the very first token: nothing reordered", []string{"-weird", "foo"}, []string{"-weird", "foo"}},
		{"bare -- stops reordering, rest (including it) untouched", []string{"foo", "--", "--now"}, []string{"foo", "--", "--now"}},
		{"trailing -h moves to front despite not being a registered flag", []string{"foo", "-h"}, []string{"-h", "foo"}},
		{"trailing --help moves to front despite not being a registered flag", []string{"foo", "--help"}, []string{"--help", "foo"}},
		{"lone dash (stdin convention) is positional, not a flag", []string{"-", "--now"}, []string{"--now", "-"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := reorderArgsForFlags(newTestFlagSet(), c.args)
			if !reflect.DeepEqual(got, c.want) && !(len(got) == 0 && len(c.want) == 0) {
				t.Errorf("reorderArgsForFlags(%v) = %v, want %v", c.args, got, c.want)
			}
		})
	}
}

func TestExtractHistorySelector(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantN     int
		wantRest  []string
		wantFound bool
		wantErr   bool
	}{
		{"no selector", []string{"foo.mp3"}, 0, []string{"foo.mp3"}, false, false},
		{"empty args", nil, 0, nil, false, false},
		{"bare -1", []string{"-1"}, 1, nil, true, false},
		{"multi-digit -23", []string{"-23"}, 23, nil, true, false},
		{"-0 is not a valid selector (no leading zero allowed)", []string{"-0"}, 0, []string{"-0"}, false, false},
		{"selector among other args, extracted", []string{"foo.mp3", "-1"}, 1, []string{"foo.mp3"}, true, false},
		{"selector before a flag and its value", []string{"-1", "--db", "x.db"}, 1, []string{"--db", "x.db"}, true, false},
		{"flag value that looks like a selector isn't mistaken for one", []string{"--db", "-1"}, 0, []string{"--db", "-1"}, false, false},
		{"after bare --, a -1 token is left untouched", []string{"--", "-1"}, 0, []string{"--", "-1"}, false, false},
		{"stops at first unrecognized flag, leaving a later -1 alone", []string{"-weird", "-1"}, 0, []string{"-weird", "-1"}, false, false},
		{"two selectors is an error", []string{"-1", "-2"}, 0, nil, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, rest, found, err := extractHistorySelector(newTestFlagSet(), c.args)
			if (err != nil) != c.wantErr {
				t.Fatalf("extractHistorySelector(%v) error = %v, wantErr %v", c.args, err, c.wantErr)
			}
			if err != nil {
				return
			}
			if n != c.wantN || found != c.wantFound {
				t.Errorf("extractHistorySelector(%v) = (n=%d, found=%v), want (n=%d, found=%v)", c.args, n, found, c.wantN, c.wantFound)
			}
			if !reflect.DeepEqual(rest, c.wantRest) && !(len(rest) == 0 && len(c.wantRest) == 0) {
				t.Errorf("extractHistorySelector(%v) rest = %v, want %v", c.args, rest, c.wantRest)
			}
		})
	}
}

func TestDecodeStoredSpotifyLink(t *testing.T) {
	cases := []struct {
		name          string
		uri           string
		wantShareType string
		wantID        string
		wantOK        bool
	}{
		{
			name:          "spotify track link as queued by resolveSpotifyItem",
			uri:           "x-sonos-spotify:spotify%3Atrack%3A6JvmSyXYZ123?sid=1&flags=32&sn=5",
			wantShareType: "track",
			wantID:        "6JvmSyXYZ123",
			wantOK:        true,
		},
		{
			name:   "plain file URL isn't a spotify link",
			uri:    "http://host/song.mp3",
			wantOK: false,
		},
		{
			name:   "empty URI",
			uri:    "",
			wantOK: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			shareType, id, ok := decodeStoredSpotifyLink(c.uri)
			if ok != c.wantOK {
				t.Fatalf("decodeStoredSpotifyLink(%q) ok = %v, want %v", c.uri, ok, c.wantOK)
			}
			if !ok {
				return
			}
			if shareType != c.wantShareType || id != c.wantID {
				t.Errorf("decodeStoredSpotifyLink(%q) = (%q, %q), want (%q, %q)", c.uri, shareType, id, c.wantShareType, c.wantID)
			}
		})
	}
}

func TestAmbiguousPatternHits(t *testing.T) {
	cases := []struct {
		name string
		hits []resolvePatternHit
		want []resolvePatternHit
	}{
		{
			name: "nil hits yields nil",
			hits: nil,
			want: nil,
		},
		{
			name: "all single-match hits yields nil",
			hits: []resolvePatternHit{
				{pattern: "a", positions: []int{1}},
				{pattern: "b", positions: []int{2}},
			},
			want: nil,
		},
		{
			name: "one multi-match hit among single-match ones is kept, order preserved",
			hits: []resolvePatternHit{
				{pattern: "a", positions: []int{1}},
				{pattern: "b", positions: []int{2, 3}},
				{pattern: "c", positions: []int{4}},
			},
			want: []resolvePatternHit{
				{pattern: "b", positions: []int{2, 3}},
			},
		},
		{
			name: "multiple multi-match hits are all kept, in order",
			hits: []resolvePatternHit{
				{pattern: "a", positions: []int{1, 2}},
				{pattern: "b", positions: []int{3}},
				{pattern: "c", positions: []int{4, 5}},
			},
			want: []resolvePatternHit{
				{pattern: "a", positions: []int{1, 2}},
				{pattern: "c", positions: []int{4, 5}},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ambiguousPatternHits(c.hits)
			if len(got) != len(c.want) {
				t.Fatalf("ambiguousPatternHits(%+v) = %+v, want %+v", c.hits, got, c.want)
			}
			for i := range got {
				if got[i].pattern != c.want[i].pattern || !intsEqual(got[i].positions, c.want[i].positions) {
					t.Errorf("ambiguousPatternHits(%+v)[%d] = %+v, want %+v", c.hits, i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestTrackKey(t *testing.T) {
	cases := []struct {
		name string
		t    queueTrack
		want string
	}{
		{"prefers ID when present", queueTrack{ID: "Q:0/3", URI: "http://host/a.mp3"}, "Q:0/3"},
		{"falls back to URI when ID is empty", queueTrack{URI: "http://host/a.mp3"}, "http://host/a.mp3"},
		{"both empty yields empty", queueTrack{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := trackKey(c.t); got != c.want {
				t.Errorf("trackKey(%+v) = %q, want %q", c.t, got, c.want)
			}
		})
	}
}

func TestFindTrackPosition(t *testing.T) {
	tracks := []queueTrack{
		{ID: "Q:0/1", URI: "http://host/a.mp3"},
		{ID: "Q:0/2", URI: "http://host/b.mp3"},
		{URI: "http://host/a.mp3"}, // duplicate URI, no ID - distinguishable from track 1 only by ID
	}

	cases := []struct {
		name    string
		key     string
		wantPos int
		wantOK  bool
	}{
		{"finds by ID", "Q:0/2", 2, true},
		{"finds by URI when the matching track has no ID (unambiguous here since track 1's trackKey is its ID, not this URI)", "http://host/a.mp3", 3, true},
		{"missing key", "Q:0/99", -1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pos, ok := findTrackPosition(tracks, c.key)
			if pos != c.wantPos || ok != c.wantOK {
				t.Errorf("findTrackPosition(_, %q) = (%d, %v), want (%d, %v)", c.key, pos, ok, c.wantPos, c.wantOK)
			}
		})
	}
}

func TestBumpTargets(t *testing.T) {
	tracks := []queueTrack{
		{ID: "Q:0/1", URI: "u1"},
		{ID: "Q:0/2", URI: "u2"},
		{ID: "Q:0/3", URI: "u3"},
		{ID: "Q:0/4", URI: "u4"},
	}

	cases := []struct {
		name            string
		selected        []int
		currentPosition int
		wantTargets     []string
		wantDropped     int
	}{
		{
			name:            "no overlap with current",
			selected:        []int{1, 4},
			currentPosition: 2,
			wantTargets:     []string{"Q:0/1", "Q:0/4"},
			wantDropped:     0,
		},
		{
			name:            "current position is dropped, preserving order of the rest",
			selected:        []int{1, 2, 4},
			currentPosition: 2,
			wantTargets:     []string{"Q:0/1", "Q:0/4"},
			wantDropped:     1,
		},
		{
			name:            "only the current position selected yields no targets",
			selected:        []int{3},
			currentPosition: 3,
			wantTargets:     nil,
			wantDropped:     1,
		},
		{
			name:            "empty selection",
			selected:        nil,
			currentPosition: 2,
			wantTargets:     nil,
			wantDropped:     0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			targets, dropped := bumpTargets(c.selected, c.currentPosition, tracks)
			if len(targets) != len(c.wantTargets) {
				t.Fatalf("bumpTargets(%v, %d) targets = %v, want %v", c.selected, c.currentPosition, targets, c.wantTargets)
			}
			for i := range targets {
				if targets[i] != c.wantTargets[i] {
					t.Errorf("bumpTargets(%v, %d) targets[%d] = %q, want %q", c.selected, c.currentPosition, i, targets[i], c.wantTargets[i])
				}
			}
			if dropped != c.wantDropped {
				t.Errorf("bumpTargets(%v, %d) dropped = %d, want %d", c.selected, c.currentPosition, dropped, c.wantDropped)
			}
		})
	}
}

func TestLikedSongLine(t *testing.T) {
	s := likedSong{
		URI:       "http://host/a.mp3",
		Title:     "Amazing Grace",
		Artist:    "Traditional",
		Album:     "Hymns",
		LikeCount: 3,
		LastLiked: time.Date(2024, 3, 2, 15, 4, 0, 0, time.UTC),
	}
	got := likedSongLine(s)
	want := " 3x  " + s.LastLiked.Local().Format("2006-01-02 15:04") + "  Traditional - Amazing Grace (Hymns)"
	if got != want {
		t.Errorf("likedSongLine(%+v) = %q, want %q", s, got, want)
	}
}

func TestLikeEntryLine(t *testing.T) {
	e := likeEntry{
		URI:     "http://host/a.mp3",
		Title:   "Amazing Grace",
		Artist:  "Traditional",
		LikedAt: time.Date(2024, 3, 2, 15, 4, 5, 0, time.UTC),
	}
	got := likeEntryLine(e)
	want := e.LikedAt.Local().Format("2006-01-02 15:04:05") + "  Traditional - Amazing Grace"
	if got != want {
		t.Errorf("likeEntryLine(%+v) = %q, want %q", e, got, want)
	}
}

func TestBuildLikeTargets(t *testing.T) {
	tracks := []queueTrack{
		{Title: "Alpha", URI: "u1"},
		{Title: "Beta", URI: "u2"},
		{Title: "Gamma", URI: "u3"},
	}

	cases := []struct {
		name      string
		positions []int
		want      []likeTarget
	}{
		{
			name:      "nil positions yields empty, non-nil slice",
			positions: nil,
			want:      []likeTarget{},
		},
		{
			name:      "single position",
			positions: []int{2},
			want:      []likeTarget{{position: 2, track: tracks[1]}},
		},
		{
			name:      "multiple positions preserve order",
			positions: []int{1, 3},
			want: []likeTarget{
				{position: 1, track: tracks[0]},
				{position: 3, track: tracks[2]},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := buildLikeTargets(c.positions, tracks)
			if len(got) != len(c.want) {
				t.Fatalf("buildLikeTargets(%v) = %+v, want %+v", c.positions, got, c.want)
			}
			for i := range got {
				if got[i].position != c.want[i].position || got[i].track.URI != c.want[i].track.URI {
					t.Errorf("buildLikeTargets(%v)[%d] = %+v, want %+v", c.positions, i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestTerminalSafetyMargin(t *testing.T) {
	cases := []struct {
		rows int
		want int
	}{
		{rows: 0, want: 0},
		{rows: 1, want: 1},
		{rows: 9, want: 1},
		{rows: 10, want: 1},
		{rows: 11, want: 2},
		{rows: 20, want: 2},
		{rows: 24, want: 3},
		{rows: 25, want: 3},
		{rows: 100, want: 10},
	}
	for _, c := range cases {
		got := terminalSafetyMargin(c.rows)
		if got != c.want {
			t.Errorf("terminalSafetyMargin(%d) = %d, want %d", c.rows, got, c.want)
		}
	}
}

func TestVisibleWindow(t *testing.T) {
	type want struct {
		start, end               int
		topEllipsis, botEllipsis bool
	}
	cases := []struct {
		name               string
		total, anchor, max int
		want               want
	}{
		{
			name:  "total fits within maxLines: no truncation",
			total: 5, anchor: 2, max: 10,
			want: want{0, 5, false, false},
		},
		{
			name:  "total equal to maxLines: no truncation",
			total: 10, anchor: 3, max: 10,
			want: want{0, 10, false, false},
		},
		{
			name:  "maxLines too small (2) returns everything untruncated",
			total: 100, anchor: 50, max: 2,
			want: want{0, 100, false, false},
		},
		{
			name:  "maxLines too small (1) returns everything untruncated",
			total: 100, anchor: 50, max: 1,
			want: want{0, 100, false, false},
		},
		{
			name:  "maxLines too small (0) returns everything untruncated",
			total: 100, anchor: 50, max: 0,
			want: want{0, 100, false, false},
		},
		{
			name:  "anchor near start of long list: top window, bottom ellipsis only",
			total: 100, anchor: 0, max: 10,
			want: want{0, 9, false, true},
		},
		{
			name:  "anchor still within start region",
			total: 100, anchor: 5, max: 10,
			want: want{0, 9, false, true},
		},
		{
			name:  "anchor in the middle of a long list: both ellipses",
			total: 100, anchor: 50, max: 10,
			want: want{46, 54, true, true},
		},
		{
			name:  "anchor near end of long list: top ellipsis only",
			total: 100, anchor: 95, max: 10,
			want: want{91, 100, true, false},
		},
		{
			name:  "anchor at the very last item",
			total: 100, anchor: 99, max: 10,
			want: want{91, 100, true, false},
		},
		{
			name:  "anchor == -1 behaves like anchor == 0",
			total: 100, anchor: -1, max: 10,
			want: want{0, 9, false, true},
		},
		{
			name:  "minimum useful maxLines (3) with anchor in the middle",
			total: 10, anchor: 5, max: 3,
			want: want{5, 6, true, true},
		},
		{
			name:  "minimum useful maxLines (3) with anchor near the end",
			total: 10, anchor: 8, max: 3,
			want: want{8, 10, true, false},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start, end, topE, botE := visibleWindow(c.total, c.anchor, c.max)
			got := want{start, end, topE, botE}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("visibleWindow(%d, %d, %d) = %+v, want %+v", c.total, c.anchor, c.max, got, c.want)
			}
		})
	}
}

func TestIsSingleSpotifyTrack(t *testing.T) {
	cases := []struct {
		name  string
		items []playItem
		want  bool
	}{
		{"single spotify track", []playItem{{Label: "spotify track abc123"}}, true},
		{"single spotify album is not a track", []playItem{{Label: "spotify album abc123"}}, false},
		{"single spotify playlist is not a track", []playItem{{Label: "spotify playlist abc123"}}, false},
		{"single plain file is not spotify at all", []playItem{{Label: "red.mp3"}}, false},
		{"empty items", nil, false},
		{"multiple items, even if the first is a track", []playItem{{Label: "spotify track abc"}, {Label: "red.mp3"}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isSingleSpotifyTrack(c.items); got != c.want {
				t.Errorf("isSingleSpotifyTrack(%+v) = %v, want %v", c.items, got, c.want)
			}
		})
	}
}

func TestParseSinceFlag(t *testing.T) {
	t.Run("empty string means no filter", func(t *testing.T) {
		got, err := parseSinceFlag("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !got.IsZero() {
			t.Errorf("parseSinceFlag(\"\") = %v, want the zero time", got)
		}
	})

	t.Run("today is local midnight today", func(t *testing.T) {
		got, err := parseSinceFlag("today")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantY, wantM, wantD := time.Now().Date()
		gotY, gotM, gotD := got.Date()
		if gotY != wantY || gotM != wantM || gotD != wantD {
			t.Errorf("parseSinceFlag(\"today\") date = %04d-%02d-%02d, want %04d-%02d-%02d", gotY, gotM, gotD, wantY, wantM, wantD)
		}
		if got.Hour() != 0 || got.Minute() != 0 || got.Second() != 0 {
			t.Errorf("parseSinceFlag(\"today\") = %v, want midnight", got)
		}
	})

	t.Run("bare date is local midnight that day", func(t *testing.T) {
		got, err := parseSinceFlag("2026-03-15")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		y, m, d := got.Date()
		if y != 2026 || m != time.March || d != 15 {
			t.Errorf("parseSinceFlag(\"2026-03-15\") date = %04d-%02d-%02d, want 2026-03-15", y, m, d)
		}
		if got.Hour() != 0 || got.Minute() != 0 {
			t.Errorf("parseSinceFlag(\"2026-03-15\") = %v, want midnight", got)
		}
	})

	t.Run("duration is that long ago from now", func(t *testing.T) {
		before := time.Now().Add(-24 * time.Hour)
		got, err := parseSinceFlag("24h")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		after := time.Now().Add(-24 * time.Hour)
		if got.Before(before) || got.After(after) {
			t.Errorf("parseSinceFlag(\"24h\") = %v, want roughly %v", got, before)
		}
	})

	t.Run("garbage is an error", func(t *testing.T) {
		if _, err := parseSinceFlag("nonsense"); err == nil {
			t.Error("expected an error, got nil")
		}
	})

	t.Run("days unit is not supported (Go's ParseDuration doesn't have it)", func(t *testing.T) {
		if _, err := parseSinceFlag("7d"); err == nil {
			t.Error("expected an error for \"7d\", got nil")
		}
	})
}

func TestHistoryPlayLine(t *testing.T) {
	p := play{
		PlayedAt: time.Date(2026, 3, 2, 15, 4, 5, 0, time.UTC),
		Title:    "Amazing Grace",
		Artist:   "John Newton",
		Album:    "Olney Hymns",
	}

	t.Run("not liked", func(t *testing.T) {
		got := historyPlayLine(p, "-1", false)
		want := "-1   " + "  " + p.PlayedAt.Local().Format("2006-01-02 15:04:05") + "  John Newton - Amazing Grace (Olney Hymns)"
		if got != want {
			t.Errorf("historyPlayLine(_, false) = %q, want %q", got, want)
		}
	})

	t.Run("liked", func(t *testing.T) {
		got := historyPlayLine(p, "-1", true)
		want := "-1   " + "\u2665 " + p.PlayedAt.Local().Format("2006-01-02 15:04:05") + "  John Newton - Amazing Grace (Olney Hymns)"
		if got != want {
			t.Errorf("historyPlayLine(_, true) = %q, want %q", got, want)
		}
	})
}

func TestTopPlayedLine(t *testing.T) {
	c := playCount{
		Title:     "Amazing Grace",
		Artist:    "John Newton",
		PlayCount: 5,
	}

	t.Run("not liked", func(t *testing.T) {
		got := topPlayedLine(c, false)
		want := "   5x  John Newton - Amazing Grace"
		if got != want {
			t.Errorf("topPlayedLine(_, false) = %q, want %q", got, want)
		}
	})

	t.Run("liked", func(t *testing.T) {
		got := topPlayedLine(c, true)
		want := "\u2665  5x  John Newton - Amazing Grace"
		if got != want {
			t.Errorf("topPlayedLine(_, true) = %q, want %q", got, want)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRemoveAllTracksFromQueue(t *testing.T) {
	origTransport := http.DefaultClient.Transport
	t.Cleanup(func() {
		http.DefaultClient.Transport = origTransport
	})

	t.Run("sends RemoveAllTracksFromQueue SOAP request", func(t *testing.T) {
		var gotURL, gotAction, gotBody string
		http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			gotAction = r.Header.Get("SOAPAction")
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read request body: %v", err)
			}
			gotBody = string(b)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("<s:Envelope/>")),
				Header:     make(http.Header),
			}, nil
		})

		if err := removeAllTracksFromQueue("192.168.1.50"); err != nil {
			t.Fatalf("removeAllTracksFromQueue() error = %v", err)
		}

		wantURL := "http://192.168.1.50:1400/MediaRenderer/AVTransport/Control"
		if gotURL != wantURL {
			t.Errorf("URL = %q, want %q", gotURL, wantURL)
		}
		wantAction := `"urn:schemas-upnp-org:service:AVTransport:1#RemoveAllTracksFromQueue"`
		if gotAction != wantAction {
			t.Errorf("SOAPAction = %q, want %q", gotAction, wantAction)
		}
		if !strings.Contains(gotBody, `<u:RemoveAllTracksFromQueue xmlns:u="urn:schemas-upnp-org:service:AVTransport:1">`) {
			t.Errorf("body missing RemoveAllTracksFromQueue element: %s", gotBody)
		}
		if !strings.Contains(gotBody, `<InstanceID>0</InstanceID>`) {
			t.Errorf("body missing InstanceID 0: %s", gotBody)
		}
	})

	t.Run("returns error on HTTP failure", func(t *testing.T) {
		http.DefaultClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(strings.NewReader("UPnP error 501")),
				Header:     make(http.Header),
			}, nil
		})

		err := removeAllTracksFromQueue("192.168.1.50")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "RemoveAllTracksFromQueue") {
			t.Errorf("error = %q, want mention of RemoveAllTracksFromQueue", err.Error())
		}
	})
}
