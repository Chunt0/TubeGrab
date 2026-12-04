// Package files: library paths and what they are. Safe path resolution (nothing
// outside the library is ever served) and collection kinds from folder paths.
package files

import (
	"os"
	"path/filepath"
	"strings"

	"tubegrab/internal/config"
)

// SafePath resolves a library path like "Music/A/B/file.m4a", refusing anything
// outside the library or inside hidden folders. It returns the resolved path of
// an existing file (or, with dirOK, a folder other than the library itself).
func SafePath(p *config.Paths, name string, dirOK bool) (string, bool) {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return "", false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	full, err := filepath.EvalSymlinks(filepath.Join(p.Downloads, filepath.FromSlash(name)))
	if err != nil || (full != p.Downloads && !strings.HasPrefix(full, p.Downloads+string(filepath.Separator))) {
		return "", false
	}
	st, err := os.Stat(full)
	if err != nil {
		return "", false
	}
	if dirOK {
		return full, st.IsDir() && full != p.Downloads
	}
	return full, st.Mode().IsRegular()
}

// Collection describes a collection folder from its path.
type Collection struct {
	Key     string  `json:"key"`
	Section string  `json:"section"`
	Artist  *string `json:"artist"`
	Year    *string `json:"year"`
	Title   string  `json:"title"`
	Kind    string  `json:"kind"` // album, singles, channel, playlist, folder
}

func CollectionInfo(key string) Collection {
	parts := strings.Split(key, "/")
	section := "Other"
	if len(parts) >= 2 {
		for _, s := range config.Sections {
			if parts[0] == s {
				section = s
			}
		}
	}
	name := parts[len(parts)-1]
	c := Collection{Key: key, Section: section, Title: name}
	switch {
	case section == "Music" && len(parts) >= 3:
		artist := parts[1]
		c.Artist = &artist
		if name == config.Singles {
			c.Kind, c.Title = "singles", "Singles"
		} else {
			c.Kind = "album"
			if m := config.YearRe.FindStringSubmatchIndex(name); m != nil {
				year := name[m[2]:m[3]]
				c.Year = &year
				c.Title = name[:m[0]]
			}
		}
	case section == "Videos":
		c.Kind = "channel"
	case section == "Playlists":
		c.Kind = "playlist"
	default:
		c.Kind = "folder"
	}
	return c
}

// IsMediaName: a media file name the library shows (not hidden).
func IsMediaName(name string) bool {
	return !strings.HasPrefix(name, ".") && config.IsMedia(name)
}
