package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A project is a repository the user worked in. Its name comes from the
// collected records, never from report text, so a heading the model invented
// does not become a project.
//
// Two things are kept per project: a timeline, read out of the daily reports
// at no cost, and a roadmap, which is the user's own Markdown file. A model
// can draft the roadmap on request, but only the user saves it.

// ProjectSummary is one row of the project list.
type ProjectSummary struct {
	Name       string `json:"name"`
	Days       int    `json:"days"`
	First      string `json:"first"`
	Last       string `json:"last"`
	Prompts    int    `json:"prompts"`
	Commits    int    `json:"commits"`
	HasRoadmap bool   `json:"hasRoadmap"`
}

// ProjectDay is what happened in a project on one day.
type ProjectDay struct {
	Date    string   `json:"date"`
	Prompts int      `json:"prompts"`
	Commits int      `json:"commits"`
	Lines   []string `json:"lines"` // the report's bullets for this project, as written
}

// ProjectDetail is everything the project page shows.
type ProjectDetail struct {
	ProjectSummary
	Roadmap  string       `json:"roadmap"`
	Timeline []ProjectDay `json:"timeline"` // newest first
}

func roadmapPath(name string) string {
	return filepath.Join(homeDir(), "projects", safeName(name), "roadmap.md")
}

// projectStats counts activity per project per day across all records.
func projectStats(cfg Config) map[string]map[string]*ProjectDay {
	out := map[string]map[string]*ProjectDay{}
	touch := func(project, date string) *ProjectDay {
		if out[project] == nil {
			out[project] = map[string]*ProjectDay{}
		}
		if out[project][date] == nil {
			out[project][date] = &ProjectDay{Date: date, Lines: []string{}}
		}
		return out[project][date]
	}
	for _, date := range listDays() {
		for _, r := range readRecords(date, cfg.Host) {
			for _, s := range r.Sessions {
				touch(s.Project, date).Prompts += len(s.Prompts)
			}
			for _, c := range r.Commits {
				touch(c.Project, date).Commits++
			}
		}
	}
	return out
}

func listProjects(cfg Config) []ProjectSummary {
	out := []ProjectSummary{}
	for name, days := range projectStats(cfg) {
		p := ProjectSummary{Name: name, Days: len(days), HasRoadmap: fileExists(roadmapPath(name))}
		for date, d := range days {
			p.Prompts += d.Prompts
			p.Commits += d.Commits
			if p.First == "" || date < p.First {
				p.First = date
			}
			if date > p.Last {
				p.Last = date
			}
		}
		out = append(out, p)
	}
	// Most recently active first; among those, the busiest.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Last != out[j].Last {
			return out[i].Last > out[j].Last
		}
		return out[i].Prompts+out[i].Commits > out[j].Prompts+out[j].Commits
	})
	return out
}

// projectLines returns what a report says under a project's heading.
func projectLines(report, name string) []string {
	lines := []string{}
	inside := false
	for _, line := range strings.Split(report, "\n") {
		if strings.HasPrefix(line, "#") {
			heading := strings.TrimSpace(strings.TrimLeft(line, "#"))
			// "name @host" is the same project on another machine.
			heading, _, _ = strings.Cut(heading, " @")
			inside = strings.HasPrefix(line, "### ") && strings.EqualFold(strings.TrimSpace(heading), name)
			continue
		}
		if inside && strings.TrimSpace(line) != "" && strings.TrimSpace(line) != openMarker {
			lines = append(lines, strings.TrimRight(line, " "))
		}
	}
	return lines
}

func projectDetail(cfg Config, name string) (ProjectDetail, bool) {
	days := projectStats(cfg)[name]
	if days == nil {
		return ProjectDetail{}, false
	}
	d := ProjectDetail{}
	for _, p := range listProjects(cfg) {
		if p.Name == name {
			d.ProjectSummary = p
		}
	}
	if raw, err := os.ReadFile(roadmapPath(name)); err == nil {
		d.Roadmap = string(raw)
	}
	for date, day := range days {
		if raw, err := os.ReadFile(reportPath(date)); err == nil {
			day.Lines = projectLines(string(raw), name)
		}
		d.Timeline = append(d.Timeline, *day)
	}
	sort.Slice(d.Timeline, func(i, j int) bool { return d.Timeline[i].Date > d.Timeline[j].Date })
	return d, true
}

func noProject(name string) error {
	return fail("daybook project list", "there is no project called %q.", name)
}

func saveRoadmap(cfg Config, name, text string) error {
	if _, ok := projectDetail(cfg, name); !ok {
		return noProject(name)
	}
	if strings.TrimSpace(text) == "" {
		if err := os.Remove(roadmapPath(name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return writeFile(roadmapPath(name), []byte(strings.TrimSpace(text)+"\n"))
}

// draftRoadmap asks the model for an updated roadmap from the project's
// history and the roadmap as it stands. One model call, made only on request.
// The result is returned, not saved: the roadmap is the user's document.
func draftRoadmap(cfg Config, name string) (string, error) {
	d, ok := projectDetail(cfg, name)
	if !ok {
		return "", noProject(name)
	}
	var hist strings.Builder
	days := 0
	for _, day := range d.Timeline { // newest first
		if len(day.Lines) == 0 {
			continue
		}
		if days++; days > 60 {
			break
		}
		hist.WriteString("\n" + day.Date + "\n" + strings.Join(day.Lines, "\n") + "\n")
	}
	if days == 0 {
		return "", fail("daybook build --from "+d.First+" --to "+d.Last,
			"no report mentions %s yet, so there is nothing to draft a roadmap from.", name)
	}
	history := hist.String()
	if r := []rune(history); cfg.MaxInputChars > 0 && len(r) > cfg.MaxInputChars {
		history = string(r[:cfg.MaxInputChars])
	}
	current := strings.TrimSpace(d.Roadmap)
	if current == "" {
		current = "(none yet)"
	}
	prompt := internalMarker + ` Update the roadmap of the project "` + name + `" from its work history.

Rules:
- Output only the roadmap in Markdown. No preamble, no closing remarks, no top-level title.
- ` + languageRule(cfg) + ` Section headings too.
- Exactly three level-2 sections, in this order, with headings that mean:
  1. "Next": what is planned or was put off. Keep every item the current roadmap plans, in the user's wording, unless the history shows it was finished. Add items the history explicitly defers. Never invent plans.
  2. "In progress": work the most recent days show as started and not finished.
  3. "Done": milestones, newest first, each with the date it was reached. Merge related bullets into one milestone; this is not a changelog.
- One line per item. Leave a section empty rather than padding it.
- Never invent work, dates or outcomes the history does not support.

Current roadmap:

` + current + `

Work history, newest day first:
` + history
	return review(cfg, prompt)
}
