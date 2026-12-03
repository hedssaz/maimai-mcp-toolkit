// Package catalog loads and queries the public song data bundled with the toolkit.
package catalog

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type object = map[string]any
type Catalog struct {
	dataDir, stateDir string
	generation        string
	refreshMu         sync.Mutex
	mu                sync.RWMutex
	songs             []*song
	aliases           []aliasEntry
	simplified        map[string]string
	jobs              map[string]object
	latestCN          []int
}
type song struct {
	ID                            string
	Title, Artist, Genre, Version string
	BPM                           float64
	Release                       string
	New, Locked                   bool
	Image                         string
	Projections                   map[string]object
	Charts                        []chart
	Aliases                       []string
}
type chart struct {
	Source, ID, Type, Level, Charter, Version string
	Index                                     int
	DS                                        *float64
	NoteCounts                                map[string]int64
	Fit                                       *float64
	FitStats                                  object
	ChartID                                   int
	CN, JP                                    bool
	Buddy                                     bool
	Kanji, Description                        string
	RawNotes                                  map[string]json.RawMessage
}

type fishSong struct {
	ID          string
	Title, Type string
	DS          []float64
	Level       []string
	CIDs        []int
	Charts      []struct {
		Notes   []int64
		Charter string
	}
	Basic struct {
		Artist, Genre, From string
		BPM                 float64
		Release             string `json:"release_date"`
		New                 bool   `json:"is_new"`
	} `json:"basic_info"`
}
type lxnsDocument struct {
	Versions []struct {
		Title   string
		Version int
	}
	Songs []struct {
		ID                   int
		Title, Artist, Genre string
		Version              int
		BPM                  float64
		Difficulties         map[string][]struct {
			Type, Level        string
			Index              int      `json:"difficulty"`
			DS                 *float64 `json:"level_value"`
			Charter            string   `json:"note_designer"`
			Version            int
			Notes              map[string]json.RawMessage
			IsBuddy            bool `json:"is_buddy"`
			Kanji, Description string
		}
	}
}
type aliasEntry struct {
	Kind      string `json:"kind"`
	Canonical string `json:"canonical"`
	Alias     string `json:"alias"`
	ID        string `json:"song_id,omitempty"`
}

func read(path string, dst any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func (c *Catalog) sourcePath(file string) string {
	if c.stateDir != "" {
		p := filepath.Join(c.stateDir, "sources", c.generation, file)
		if _, e := os.Stat(p); e == nil {
			return p
		}
	}
	return filepath.Join(c.dataDir, file)
}
func Open(dataDir, stateDir string) (*Catalog, error) {

	c := &Catalog{dataDir: dataDir, stateDir: stateDir, jobs: map[string]object{}}
	if stateDir != "" {
		if b, e := os.ReadFile(filepath.Join(stateDir, "sources", "CURRENT")); e == nil {
			g := strings.TrimSpace(string(b))
			if !validGeneration(g) {
				return nil, fmt.Errorf("invalid catalog generation")
			}
			c.generation = g
		} else if !os.IsNotExist(e) {
			return nil, fmt.Errorf("cannot read catalog generation")
		}
	}
	if e := c.reload(); e != nil {
		return nil, e
	}
	if stateDir != "" {
		if e := read(filepath.Join(stateDir, "aliases.json"), &c.aliases); e != nil && !os.IsNotExist(e) {
			return nil, fmt.Errorf("invalid alias state")
		}
	}
	return c, nil
}
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	default:
		return fmt.Sprint(v)
	}
}
func idValue(s string) any {
	if n, e := strconv.Atoi(s); e == nil {
		return n
	}
	return s
}
func baseID(s, typ string) string {
	n, e := strconv.Atoi(s)
	if e != nil {
		return s
	}
	if typ == "DX" && n >= 10000 && n < 20000 {
		return strconv.Itoa(n - 10000)
	}
	return s
}
func notesFromFish(a []int64) map[string]int64 {
	if len(a) != 4 && len(a) != 5 {
		return nil
	}
	out := map[string]int64{"tap": a[0], "hold": a[1], "slide": a[2], "touch": 0, "break": a[len(a)-1]}
	if len(a) == 5 {
		out["touch"] = a[3]
	}
	for _, v := range a {
		out["total"] += v
	}
	return out
}
func lxnsNotes(raw map[string]json.RawMessage) map[string]int64 {
	if len(raw) == 0 {
		return nil
	}
	result := map[string]int64{}
	for _, key := range []string{"total", "tap", "hold", "slide", "touch", "break"} {
		if b := raw[key]; len(b) > 0 {
			var v int64
			if json.Unmarshal(b, &v) == nil {
				result[key] = v
			}
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}
func (c *Catalog) reload() error {
	var fish []fishSong
	var lxns lxnsDocument
	if e := read(c.sourcePath("divingfish_song_list.json"), &fish); e != nil {
		return fmt.Errorf("cannot load Water Fish catalog: %w", e)
	}
	if e := read(c.sourcePath("lxns_song_list.json"), &lxns); e != nil {
		return fmt.Errorf("cannot load LXNS catalog: %w", e)
	}
	if len(fish) == 0 || len(lxns.Songs) == 0 {
		return fmt.Errorf("empty catalog source")
	}
	songs := map[string]*song{}
	var fits struct{ Charts map[string][]object }
	_ = read(c.sourcePath("divingfish_chart_stats.json"), &fits)
	fetch := func(id string) *song {
		if s := songs[id]; s != nil {
			return s
		}
		s := &song{ID: id, Projections: map[string]object{}, Aliases: []string{}, Charts: []chart{}}
		songs[id] = s
		return s
	}
	for _, f := range fish {
		typ := f.Type
		if typ == "SD" {
			typ = "ST"
		}
		id := baseID(f.ID, typ)
		s := fetch(id)
		if s.Title == "" {
			s.Title, s.Artist, s.Genre, s.Version, s.BPM, s.Release, s.New = f.Title, f.Basic.Artist, f.Basic.Genre, f.Basic.From, f.Basic.BPM, f.Basic.Release, f.Basic.New
		}
		s.New = s.New || f.Basic.New
		if _, ok := s.Projections["divingfish"]; !ok {
			s.Projections["divingfish"] = object{"id": idValue(id), "source_id": idValue(f.ID), "title": f.Title, "artist": f.Basic.Artist, "genre": f.Basic.Genre, "version": f.Basic.From, "bpm": f.Basic.BPM}
		}
		for i, ch := range f.Charts {
			row := chart{Source: "divingfish", ID: f.ID, Type: typ, Index: i, Charter: ch.Charter, Version: f.Basic.From, NoteCounts: notesFromFish(ch.Notes), CN: true}
			if i < len(f.Level) {
				row.Level = f.Level[i]
			}
			if i < len(f.DS) {
				row.DS = &f.DS[i]
			}
			if i < len(f.CIDs) {
				row.ChartID = f.CIDs[i]
			}
			if a := fits.Charts[f.ID]; i < len(a) {
				if v, ok := a[i]["fit_diff"].(float64); ok {
					row.Fit = &v
					row.FitStats = a[i]
				}
			}
			s.Charts = append(s.Charts, row)
		}
	}
	versionNames := map[int]string{}
	for _, v := range lxns.Versions {
		versionNames[v.Version] = v.Title
	}
	versionsWithRegular := map[int]bool{}
	for _, f := range lxns.Songs {
		versionsWithRegular[f.Version] = versionsWithRegular[f.Version] || len(f.Difficulties["standard"]) > 0 || len(f.Difficulties["dx"]) > 0
	}
	newest := []int{}
	for v := range versionsWithRegular {
		newest = append(newest, v)
	}
	slices.Sort(newest)
	slices.Reverse(newest)
	kept := 1
	if len(newest) > 1 && !versionsWithRegular[newest[0]] {
		kept = 2
	}
	newest = newest[:min(kept, len(newest))]
	for _, f := range lxns.Songs {
		id := strconv.Itoa(f.ID)
		s := fetch(id)
		if s.Title == "" {
			s.Title, s.Artist, s.Genre, s.Version, s.BPM = f.Title, f.Artist, f.Genre, versionNames[f.Version], f.BPM
		}
		s.Projections["cn"] = object{"id": f.ID, "source_id": strconv.Itoa(f.ID), "title": f.Title, "artist": f.Artist, "genre": f.Genre, "version": f.Version, "bpm": f.BPM}
		s.New = s.New || slices.Contains(newest, f.Version)
		for _, t := range []string{"standard", "dx", "utage"} {
			for _, ch := range f.Difficulties[t] {
				typ := map[string]string{"standard": "ST", "dx": "DX", "utage": "UTAGE"}[t]
				version := versionNames[ch.Version]
				if version == "" {
					version = versionNames[f.Version]
				}
				if version == "" && ch.Version != 0 {
					version = strconv.Itoa(ch.Version)
				}
				row := chart{Source: "cn", ID: id, Type: typ, Index: ch.Index, Level: ch.Level, DS: ch.DS, Charter: ch.Charter, Version: version, NoteCounts: lxnsNotes(ch.Notes), CN: true, Buddy: ch.IsBuddy, Kanji: ch.Kanji, Description: ch.Description, RawNotes: ch.Notes}
				if t == "utage" {
					row.DS = nil
				}
				for _, old := range s.Charts {
					if old.Source == "divingfish" && old.Type == row.Type && old.Index == row.Index {
						row.Fit, row.FitStats = old.Fit, old.FitStats
						break
					}
				}
				s.Charts = append(s.Charts, row)
			}
		}
	}
	byTitle := map[string][]*song{}
	for _, s := range songs {
		k := strings.ToLower(s.Title)
		byTitle[k] = append(byTitle[k], s)
	}
	var cn []struct {
		Title, Artist, Category, Version string
		Image                            string `json:"image_file"`
	}
	if e := read(c.sourcePath("maidata_cn.json"), &cn); e == nil {
		for _, row := range cn {
			for _, s := range byTitle[strings.ToLower(row.Title)] {
				if s.Image == "" {
					s.Image = row.Image
				}
				s.Projections["official"] = object{"title": row.Title, "artist": row.Artist, "genre": row.Category, "version": row.Version}
			}
		}
	}
	var fishAliases struct {
		Content []struct {
			ID    int `json:"SongID"`
			Alias []string
		}
	}
	if read(c.sourcePath("music_alias.json"), &fishAliases) == nil {
		for _, a := range fishAliases.Content {
			if s := songs[strconv.Itoa(a.ID)]; s != nil {
				s.Aliases = append(s.Aliases, a.Alias...)
			}
		}
	}
	var lxAliases struct {
		Aliases []struct {
			ID      int `json:"song_id"`
			Aliases []string
		}
	}
	if read(c.sourcePath("lxns_alias_list.json"), &lxAliases) == nil {
		for _, a := range lxAliases.Aliases {
			if s := songs[strconv.Itoa(a.ID)]; s != nil {
				s.Aliases = append(s.Aliases, a.Aliases...)
			}
		}
	}
	var py struct {
		Aliases []struct {
			ID      string `json:"song_id"`
			Aliases []string
		}
	}
	if read(c.sourcePath("pinyin_aliases.json"), &py) == nil {
		for _, a := range py.Aliases {
			if s := songs[strings.Trim(a.ID, "\"")]; s != nil {
				s.Aliases = append(s.Aliases, a.Aliases...)
			}
		}
	}
	if f, e := os.Open(c.sourcePath("aliases.csv")); e == nil {
		rows := csv.NewReader(f)
		rows.FieldsPerRecord = -1
		rows.LazyQuotes = true
		for {
			row, err := rows.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			if len(row) > 1 {
				for _, s := range byTitle[strings.ToLower(strings.TrimSpace(row[0]))] {
					s.Aliases = append(s.Aliases, row[1:]...)
				}
			}
		}
		f.Close()
	}
	var simp map[string]string
	_ = read(c.sourcePath("zh_t2s.json"), &simp)
	list := make([]*song, 0, len(songs))
	for _, s := range songs {
		s.Aliases = slices.DeleteFunc(s.Aliases, func(s string) bool { return strings.TrimSpace(s) == "" })
		slices.Sort(s.Aliases)
		s.Aliases = slices.Compact(s.Aliases)
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b *song) int {
		ai, ae := strconv.Atoi(a.ID)
		bi, be := strconv.Atoi(b.ID)
		if ae == nil && be == nil {
			return ai - bi
		}
		if ae == nil {
			return -1
		}
		if be == nil {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	c.songs, c.simplified, c.latestCN = list, simp, newest
	return nil
}
