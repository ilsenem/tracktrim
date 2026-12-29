package group

import (
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"tracktrim/internal/media"
)

// Group is a set of files with identical ordered audio and subtitle tracks.
type Group struct {
	ID            string // "G1", "G2", ...
	Files         []media.File
	Audio         []media.Stream
	Subtitles     []media.Stream
	KeepAudio     []bool
	KeepSubtitles []bool
}

// Job is a single planned remux operation.
type Job struct {
	Source           string
	RelPath          string
	Size             int64
	Duration         float64
	MtimeNS          int64
	FileMode         fs.FileMode
	KeptStreams      []media.Stream
	RemovedAudio     int
	RemovedSubtitles int
}

func hasDisposition(s media.Stream, name string) bool {
	for _, d := range s.Dispositions {
		if d == name {
			return true
		}
	}
	return false
}

func writeString(b *strings.Builder, s string) {
	b.WriteString(strconv.Itoa(len(s)))
	b.WriteByte(':')
	b.WriteString(s)
	b.WriteByte('\x00')
}

func writeInt(b *strings.Builder, n int) {
	b.WriteString(strconv.Itoa(n))
	b.WriteByte('\x00')
}

func writeBool(b *strings.Builder, v bool) {
	b.WriteString(strconv.FormatBool(v))
	b.WriteByte('\x00')
}

func encodeGroupKey(audio, subtitles []media.Stream) string {
	var b strings.Builder
	writeInt(&b, len(audio))
	for _, s := range audio {
		writeString(&b, s.CodecName)
		writeString(&b, s.Profile)
		writeInt(&b, s.Channels)
		writeString(&b, s.ChannelLayout)
		writeInt(&b, s.SampleRate)
		writeString(&b, s.Language)
		writeString(&b, s.Title)
		writeBool(&b, hasDisposition(s, "default"))
		writeBool(&b, hasDisposition(s, "forced"))
	}
	writeInt(&b, len(subtitles))
	for _, s := range subtitles {
		writeString(&b, s.CodecName)
		writeString(&b, s.Language)
		writeString(&b, s.Title)
		writeBool(&b, hasDisposition(s, "default"))
		writeBool(&b, hasDisposition(s, "forced"))
	}
	return b.String()
}

// BuildGroups groups files by their ordered audio and subtitle track sets.
func BuildGroups(files []media.File) []Group {
	index := make(map[string]int)
	var groups []Group
	for _, f := range files {
		key := encodeGroupKey(f.Audio, f.Subtitles)
		idx, ok := index[key]
		if !ok {
			idx = len(groups)
			index[key] = idx
			keepAudio := make([]bool, len(f.Audio))
			for i := range keepAudio {
				keepAudio[i] = true
			}
			keepSubtitles := make([]bool, len(f.Subtitles))
			for i := range keepSubtitles {
				keepSubtitles[i] = true
			}
			groups = append(groups, Group{
				Files:         []media.File{f},
				Audio:         append([]media.Stream(nil), f.Audio...),
				Subtitles:     append([]media.Stream(nil), f.Subtitles...),
				KeepAudio:     keepAudio,
				KeepSubtitles: keepSubtitles,
			})
			continue
		}
		groups[idx].Files = append(groups[idx].Files, f)
	}

	keys := make([]string, len(groups))
	for i := range groups {
		keys[i] = encodeGroupKey(groups[i].Audio, groups[i].Subtitles)
	}
	order := make([]int, len(groups))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ga := groups[order[a]]
		gb := groups[order[b]]
		if len(ga.Files) != len(gb.Files) {
			return len(ga.Files) > len(gb.Files)
		}
		return keys[order[a]] < keys[order[b]]
	})

	sorted := make([]Group, len(groups))
	for i, idx := range order {
		sorted[i] = groups[idx]
		sorted[i].ID = "G" + strconv.Itoa(i+1)
	}
	return sorted
}

// BuildJobs creates remux jobs for files that lose at least one track.
func BuildJobs(groups []Group) []Job {
	var jobs []Job
	for gi := range groups {
		g := &groups[gi]
		for fi := range g.Files {
			f := g.Files[fi]
			if len(f.Audio) != len(g.KeepAudio) {
				panic(fmt.Sprintf("group %s file %s: audio track count %d does not match selection length %d",
					g.ID, f.RelPath, len(f.Audio), len(g.KeepAudio)))
			}
			if len(f.Subtitles) != len(g.KeepSubtitles) {
				panic(fmt.Sprintf("group %s file %s: subtitle track count %d does not match selection length %d",
					g.ID, f.RelPath, len(f.Subtitles), len(g.KeepSubtitles)))
			}

			removedIndex := make(map[int]struct{})
			removedAudio := 0
			for i, keep := range g.KeepAudio {
				if !keep {
					removedAudio++
					removedIndex[f.Audio[i].Index] = struct{}{}
				}
			}
			removedSubtitles := 0
			for i, keep := range g.KeepSubtitles {
				if !keep {
					removedSubtitles++
					removedIndex[f.Subtitles[i].Index] = struct{}{}
				}
			}
			if removedAudio == 0 && removedSubtitles == 0 {
				continue
			}

			kept := make([]media.Stream, 0, len(f.Streams)-removedAudio-removedSubtitles)
			for _, s := range f.Streams {
				if _, removed := removedIndex[s.Index]; removed {
					continue
				}
				kept = append(kept, s)
			}
			sort.Slice(kept, func(i, j int) bool {
				return kept[i].Index < kept[j].Index
			})
			jobs = append(jobs, Job{
				Source:           f.Path,
				RelPath:          f.RelPath,
				Size:             f.Size,
				Duration:         f.Duration,
				MtimeNS:          f.MtimeNS,
				FileMode:         f.FileMode,
				KeptStreams:      kept,
				RemovedAudio:     removedAudio,
				RemovedSubtitles: removedSubtitles,
			})
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		return jobs[i].RelPath < jobs[j].RelPath
	})
	return jobs
}

// CountFilesLosingAllAudio counts files in groups that keep no audio tracks.
func CountFilesLosingAllAudio(groups []Group) int {
	count := 0
	for _, g := range groups {
		if len(g.Audio) == 0 {
			continue
		}
		anyKept := false
		for _, keep := range g.KeepAudio {
			if keep {
				anyKept = true
				break
			}
		}
		if !anyKept {
			count += len(g.Files)
		}
	}
	return count
}
