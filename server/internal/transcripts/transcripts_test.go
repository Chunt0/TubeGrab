package transcripts

import (
	"reflect"
	"testing"
)

func TestTimestamps(t *testing.T) {
	for in, want := range map[string]float64{"01:02:03.500": 3723.5, "02:03,250": 123.25, "nonsense": 0} {
		if got := ts(in); got != want {
			t.Errorf("ts(%q) = %v, want %v", in, got, want)
		}
	}
}

const vtt = `WEBVTT
Kind: captions
Language: en

00:00:01.000 --> 00:00:03.000 align:start position:0%
hello<00:00:01.500><c> there</c>

00:00:03.000 --> 00:00:03.010
hello there

00:00:03.010 --> 00:00:05.000
hello there
general &amp; friends

00:00:20.000 --> 00:00:22.000
much later
`

func TestRollingCaptionsCollapseIntoOneLineEach(t *testing.T) {
	want := []Segment{
		{1.0, 3.01, "hello there"},
		{3.01, 11.01, "general & friends"}, // lasts until the next line, at most 8 s
		{20.0, 22.0, "much later"},
	}
	if got := ParseVTT(vtt); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}
