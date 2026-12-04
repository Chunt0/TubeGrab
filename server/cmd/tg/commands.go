package main

import (
	"fmt"
	"os"
	"strings"
)

func b(names ...string) opt { return opt{names: names, kind: "bool"} }

func commands() []*command {
	genreHelp := "any genre containing this (repeat: any of them)"
	return []*command{
		{name: "stats", help: "overview", run: cmdStats},
		{name: "albums", help: "albums and singles folders", run: cmdAlbums, opts: []opt{
			{names: []string{"--genre"}, kind: "append", help: genreHelp},
			{names: []string{"--artist"}, kind: "append"},
			{names: []string{"--years"}, kind: "str", help: "1990-1999, or 1994"},
			{names: []string{"--fav"}, kind: "bool", help: "hearted albums only"},
			{names: []string{"--disliked"}, kind: "bool", help: "disliked albums (or by disliked artists) only"},
			{names: []string{"--limit"}, kind: "int", def: 400},
		}},
		{name: "songs", help: "songs, filtered", run: cmdSongs, opts: []opt{
			{names: []string{"--genre"}, kind: "append", help: "its album/artist has a genre containing this (repeat: any)"},
			{names: []string{"--not-genre"}, kind: "append"},
			{names: []string{"--artist"}, kind: "append", help: "artist contains this (repeat: any)"},
			{names: []string{"--not-artist"}, kind: "append"},
			{names: []string{"--album"}, kind: "append"},
			{names: []string{"--q"}, kind: "str", help: "words in title / artist / album (all of them)"},
			{names: []string{"--years"}, kind: "str", help: "1990-1999, or 1994"},
			{names: []string{"--fav"}, kind: "bool", help: "hearted songs"},
			{names: []string{"--fav-any"}, kind: "bool", help: "hearted songs, or songs of hearted albums / artists"},
			{names: []string{"--disliked"}, kind: "bool", help: "only disliked songs, or songs of disliked albums / artists"},
			{names: []string{"--with-disliked"}, kind: "bool", help: "don't leave disliked songs out"},
			{names: []string{"--min-plays"}, kind: "int", def: 0},
			{names: []string{"--unplayed"}, kind: "bool", help: "never played"},
			{names: []string{"--not-since"}, kind: "int", metavar: "DAYS", help: "not played in the last DAYS days (or never)"},
			{names: []string{"--min-minutes"}, kind: "float"},
			{names: []string{"--max-minutes"}, kind: "float"},
			{names: []string{"--sort"}, kind: "str", def: "artist", choices: []string{"artist", "title", "year", "plays", "played", "random"}},
			{names: []string{"--seed"}, kind: "int"},
			{names: []string{"--limit"}, kind: "int", def: 300},
		}},
		{name: "playlists", help: "your playlists", run: cmdPlaylists},
		{name: "show", help: "one playlist", run: cmdShow, pos: []pos{{name: "id", nargs: "1"}},
			opts: []opt{{names: []string{"--notes"}, kind: "bool", help: "print the notes too"}}},
		{name: "create", help: "new playlist from song ids", run: cmdCreate,
			pos:  []pos{{name: "title", nargs: "1"}, {name: "ids", nargs: "*", help: "song ids; none (or -) reads them from stdin"}},
			opts: []opt{{names: []string{"-d", "--description"}, kind: "str"}}},
		{name: "add", help: "append songs", run: cmdAdd, pos: []pos{{name: "id", nargs: "1"}, {name: "ids", nargs: "*"}}},
		{name: "replace", help: "new song list", run: cmdReplace, pos: []pos{{name: "id", nargs: "1"}, {name: "ids", nargs: "*"}}},
		{name: "rename", help: "new title / description", run: cmdRename,
			pos:  []pos{{name: "id", nargs: "1"}, {name: "title", nargs: "1"}},
			opts: []opt{{names: []string{"-d", "--description"}, kind: "str"}}},
		{name: "notes", help: "notes on a playlist and its songs (shown in the app)", run: cmdNotes,
			pos: []pos{{name: "id", nargs: "1"}},
			opts: []opt{
				{names: []string{"-f", "--file"}, kind: "str", help: "the playlist's notes (- reads stdin); replaces them"},
				{names: []string{"--songs"}, kind: "str", help: `per-song notes: JSON {song id: note}, or "## <song id>" blocks (- reads stdin); merged, an empty note removes one`},
				{names: []string{"--clear"}, kind: "bool", help: "remove the playlist's notes"},
			}},
		{name: "dislikes", help: "what the user dislikes", run: cmdDislikes},
		{name: "dislike", help: "dislike songs (ids), albums (keys) or artists (names)", run: cmdMark("dislike"),
			pos: []pos{{name: "kind", nargs: "1", choices: []string{"song", "album", "artist"}}, {name: "ids", nargs: "+"}}},
		{name: "undislike", help: "undislike songs (ids), albums (keys) or artists (names)", run: cmdMark("undislike"),
			pos: []pos{{name: "kind", nargs: "1", choices: []string{"song", "album", "artist"}}, {name: "ids", nargs: "+"}}},
		{name: "delete", help: "delete songs / albums from the library (lists them first)", run: cmdDelete,
			pos: []pos{{name: "ids", nargs: "*", help: "song ids"}},
			opts: []opt{
				{names: []string{"--album"}, kind: "append", metavar: "KEY", help: "an album's key (repeat)"},
				{names: []string{"--artist"}, kind: "append", help: "every album and single of this artist (repeat)"},
				{names: []string{"--yes"}, kind: "bool", help: "really delete (only after the user agreed)"},
			}},
		{name: "similar", help: "songs that sound like one (taste service)", run: cmdSimilar,
			pos: []pos{{name: "id", nargs: "1"}},
			opts: []opt{
				{names: []string{"-n"}, kind: "int", def: 20},
				{names: []string{"--other-artists"}, kind: "bool", help: "not the same artist"},
				{names: []string{"--sound"}, kind: "float", help: soundHelp},
			}},
		{name: "search", help: "songs whose sound matches words (taste service)", run: cmdSearch,
			pos: []pos{{name: "words", nargs: "1"}},
			opts: []opt{
				{names: []string{"-n"}, kind: "int", def: 20},
				{names: []string{"--taste"}, kind: "float", def: 0.0, help: "0..1: blend in the user's taste"},
			}},
		{name: "taste", help: "the taste model's guesses (unmarked songs)", run: cmdTaste,
			exclusive: [][]string{{"bottom", "unsure"}},
			opts: []opt{
				{names: []string{"--bottom"}, kind: "bool", help: "least likely to be liked"},
				{names: []string{"--unsure"}, kind: "bool", help: "where a mark would teach it most"},
				{names: []string{"--all"}, kind: "bool", help: "include songs already marked"},
				{names: []string{"-n"}, kind: "int", def: 30},
			}},
		{name: "explain", help: "why a song scores as it does", run: cmdExplain, pos: []pos{{name: "id", nargs: "1"}}},
		{name: "profile", help: "the user's taste in words", run: cmdProfile},
		{name: "mix", help: "build a playlist with the taste model", run: cmdMix, opts: []opt{
			{names: []string{"--seed"}, kind: "append", metavar: "ID", help: "start from / sound like this song (repeat)"},
			{names: []string{"--text"}, kind: "str", help: "what it should sound like, in words"},
			{names: []string{"-n"}, kind: "int", def: 20, help: "songs (default 20)"},
			{names: []string{"--minutes"}, kind: "float", help: "length instead of a song count"},
			{names: []string{"--taste"}, kind: "float", def: 0.5, help: "0..1: relevance vs the user's taste (default 0.5)"},
			{names: []string{"--discover"}, kind: "float", def: 0.15, help: "share of songs the model is unsure of (default 0.15)"},
			{names: []string{"--variety"}, kind: "float", def: 0.3, help: "push songs apart (default 0.3)"},
			{names: []string{"--per-artist"}, kind: "int", def: 2},
			{names: []string{"--per-album"}, kind: "int", def: 2},
			{names: []string{"--bpm"}, kind: "str", help: "tempo range, e.g. 90-120 (half / double time counts)"},
			{names: []string{"--arc"}, kind: "str", def: "flow", choices: []string{"flow", "rise", "fall", "peak"}, help: "energy over the playlist"},
			{names: []string{"--fresh"}, kind: "bool", help: "nothing it recommended before"},
			{names: []string{"--no-seeds"}, kind: "bool", help: "leave the seed songs out"},
			{names: []string{"--create"}, kind: "bool", help: "save it as a playlist"},
			{names: []string{"--title"}, kind: "str"},
			{names: []string{"-d", "--description"}, kind: "str"},
			{names: []string{"--into"}, kind: "str", metavar: "PLAYLIST_ID", help: "replace this playlist's songs instead"},
			{names: []string{"--sound"}, kind: "float", help: soundHelp},
		}},
		{name: "discover", help: "songs to heart or dislike, so the model learns", run: cmdDiscover, opts: []opt{
			{names: []string{"-n"}, kind: "int", def: 20},
			{names: []string{"--create"}, kind: "bool"},
			{names: []string{"--title"}, kind: "str"},
			{names: []string{"--seed"}, kind: "int", help: "vary the picks"},
		}},
		{name: "changes", help: "marks and plays since the last snapshot", run: cmdChanges},
		{name: "feedback", help: "how the playlists it made were received", run: cmdFeedback},
		{name: "eval", help: "how well the model predicts held-out artists", run: cmdEval},
		{name: "taste-status", help: "the taste service's index and model", run: cmdTasteStatus},
	}
}

func topUsage(cmds []*command) string {
	var names []string
	for _, c := range cmds {
		names = append(names, c.name)
	}
	return "usage: tg [-h] {" + strings.Join(names, ",") + "} ..."
}

func run(argv []string) {
	cmds := commands()
	if len(argv) == 0 {
		fmt.Fprintf(os.Stderr, "%s\ntg: error: the following arguments are required: cmd\n", topUsage(cmds))
		exit(2)
		return
	}
	if argv[0] == "-h" || argv[0] == "--help" {
		fmt.Fprintf(out, "%s\n\nTubeGrab library and playlists.\n\ncommands:\n", topUsage(cmds))
		for _, c := range cmds {
			fmt.Fprintf(out, "  %-14s %s\n", c.name, c.help)
		}
		fmt.Fprintln(out, "\ntg COMMAND -h: that command's options.")
		return
	}
	for _, c := range cmds {
		if c.name == argv[0] {
			c.run(c.parse(argv[1:]))
			return
		}
	}
	var names []string
	for _, c := range cmds {
		names = append(names, "'"+c.name+"'")
	}
	fmt.Fprintf(os.Stderr, "%s\ntg: error: argument cmd: invalid choice: '%s' (choose from %s)\n", topUsage(cmds), argv[0], strings.Join(names, ", "))
	exit(2)
}

func main() { run(os.Args[1:]) }
