package auditevent

import (
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var record = regexp.MustCompile(`^(?:node=([^\s]+) )?type=([A-Z0-9_]+|UNKNOWN\[[0-9]+\]) msg=audit\(([0-9]{1,14}\.[0-9]{3}:[0-9]{1,20})\):(.*)$`)
var field = regexp.MustCompile(`(?:^|[ \t])([A-Za-z0-9_]+)=("(?:[^"\\]|\\.)*"|[^ \t"]+)`)
var hexField = regexp.MustCompile(`^(?:[0-9A-F]{2})+$`)

type Summary struct {
	ID         string           `json:"id"`
	Node       string           `json:"node,omitempty"`
	Time       time.Time        `json:"time"`
	User       string           `json:"user"`
	AUID       *uint32          `json:"auid,omitempty"`
	EUID       *uint32          `json:"euid,omitempty"`
	Process    string           `json:"process"`
	PID        uint32           `json:"pid,omitempty"`
	Exe        string           `json:"exe,omitempty"`
	Operation  string           `json:"operation"`
	Paths      []string         `json:"paths"`
	Success    *bool            `json:"success"`
	Exit       *int64           `json:"exit,omitempty"`
	Directory  *DirectoryEvent  `json:"directory,omitempty"`
	Permission *PermissionEvent `json:"permission,omitempty"`
}

type PermissionEvent struct {
	Preset string `json:"preset"`
	Change string `json:"change,omitempty"`
}

func RawSummary(id string, stamp time.Time, ruleType, preset string) Summary {
	result := Summary{ID: id, Time: stamp, Paths: []string{}}
	switch ruleType {
	case DirectoryRuleType:
		result.Directory = &DirectoryEvent{Incomplete: true, PathRecords: []DirectoryPath{}}
	case PermissionRuleType:
		result.Permission = &PermissionEvent{Preset: preset}
	}
	return result
}

func Time(id string) (time.Time, bool) {
	stamp, _, ok := strings.Cut(id, ":")
	ms, err := strconv.ParseInt(strings.Replace(stamp, ".", "", 1), 10, 64)
	return time.UnixMilli(ms).UTC(), ok && err == nil
}

func fields(raw string) map[string]string {
	out := make(map[string]string)
	for _, entry := range field.FindAllStringSubmatch(raw, -1) {
		if _, seen := out[entry[1]]; !seen {
			out[entry[1]] = entry[2]
		}
	}
	return out
}

func text(raw string) string {
	if raw == "(null)" {
		return ""
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		return raw[1 : len(raw)-1]
	}
	return raw
}

func encodedText(raw string) string {
	if hexField.MatchString(raw) {
		decoded, _ := hex.DecodeString(raw)
		if utf8.Valid(decoded) && !strings.ContainsRune(string(decoded), 0) {
			return string(decoded)
		}
	}
	return text(raw)
}

var fileSyscalls = map[string]map[string]string{
	"c000003e": {"2": "open", "59": "execve", "82": "rename", "87": "unlink", "90": "chmod", "91": "fchmod", "165": "mount", "166": "umount2", "188": "setxattr",
		"189": "lsetxattr", "190": "fsetxattr", "197": "removexattr", "257": "openat", "263": "unlinkat", "264": "renameat", "268": "fchmodat", "316": "renameat2", "322": "execveat", "437": "openat2"},
	"c00000b7": {"5": "setxattr", "6": "lsetxattr", "7": "fsetxattr", "14": "removexattr", "35": "unlinkat",
		"38": "renameat", "39": "umount2", "40": "mount", "52": "fchmod", "53": "fchmodat", "56": "openat", "221": "execve", "276": "renameat2", "281": "execveat", "437": "openat2"},
}

func operation(raw, enriched map[string]string, directory bool) string {
	name := text(enriched["SYSCALL"])
	if name == "" {
		number := raw["syscall"]
		name = rawSyscallName(raw["arch"], number, directory)
		if name == "" && number != "" {
			return "syscall " + number
		}
	}
	if name == "open" || name == "openat" {
		arg := "a1"
		if name == "openat" {
			arg = "a2"
		}
		flags, err := strconv.ParseUint(raw[arg], 16, 64)
		if err == nil && (flags&3 == 1 || flags&3 == 2) {
			return "open_write"
		}
	}
	return name
}

func rawSyscallName(arch, number string, directory bool) string {
	name := fileSyscalls[arch][number]
	if name == "" && directory {
		name = directorySyscalls[arch][number]
	}
	return name
}

// Summaries never invent a path from another event or infer a content change.
// The caller retains the original records for unknown and partially parsed data.
func Summaries(output string) []Summary {
	return summarize(output, FileRuleType, "")
}

func summarize(output, ruleType, preset string) []Summary {
	ownership := ruleType == PermissionRuleType && preset == FileOwnershipPreset
	directory := ruleType == DirectoryRuleType
	type group struct {
		summary        Summary
		syscalls       int
		expectedItems  string
		directoryPaths []DirectoryPath
	}
	index := make(map[string]int)
	var groups []group
	for line := range strings.SplitSeq(output, "\n") {
		m := record.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		stamp, ok := Time(m[3])
		if !ok {
			continue
		}
		identity := m[1] + "\x00" + m[3]
		i, exists := index[identity]
		if !exists {
			i = len(groups)
			index[identity] = i
			summary := RawSummary(m[3], stamp, ruleType, preset)
			summary.Node = m[1]
			groups = append(groups, group{summary: summary})
		}
		g := &groups[i]
		raw, enriched, _ := strings.Cut(m[4], "\x1d")
		switch m[2] {
		case "SYSCALL":
			f, extra := fields(raw), fields(enriched)
			g.syscalls++
			g.expectedItems = f["items"]
			auid := f["auid"]
			if auid == "-1" || auid == "unset" {
				auid = "4294967295"
			}
			g.summary.AUID, g.summary.User = nil, ""
			if id, err := strconv.ParseUint(auid, 10, 32); err == nil {
				loginUID := uint32(id)
				g.summary.AUID = &loginUID
				if loginUID != ^uint32(0) {
					g.summary.User = text(extra["AUID"])
					if g.summary.User == "" || g.summary.User == "unset" {
						g.summary.User = auid
					}
				}
			}
			g.summary.EUID = nil
			if id, err := strconv.ParseUint(f["euid"], 10, 32); err == nil && id < uint64(^uint32(0)) {
				effectiveUID := uint32(id)
				g.summary.EUID = &effectiveUID
			}
			g.summary.Process = encodedText(f["comm"])
			g.summary.Exe = encodedText(f["exe"])
			if pid, err := strconv.ParseUint(f["pid"], 10, 32); err == nil {
				g.summary.PID = uint32(pid)
			}
			g.summary.Operation = operation(f, extra, directory)
			if ruleType == SyscallRuleType {
				if exit, err := strconv.ParseInt(f["exit"], 10, 64); err == nil {
					g.summary.Exit = &exit
				}
			}
			if ownership {
				g.summary.Operation, g.summary.Permission.Change = ownershipOperation(f)
			}
			switch f["success"] {
			case "yes", "no":
				success := f["success"] == "yes"
				g.summary.Success = &success
			}
		case "PATH":
			f := fields(raw)
			if directory {
				g.directoryPaths = append(g.directoryPaths, directoryPath(f))
			}
			if f["nametype"] != "PARENT" {
				if path := encodedText(f["name"]); path != "" && !slices.Contains(g.summary.Paths, path) {
					g.summary.Paths = append(g.summary.Paths, path)
				}
			}
		}
	}
	results := make([]Summary, 0, len(groups))
	for _, g := range groups {
		if g.syscalls > 0 {
			if ownership && g.syscalls != 1 {
				g.summary.Operation, g.summary.Permission.Change = "", ""
			}
			if directory {
				g.summary.Directory = describeDirectory(g.summary.Operation, g.expectedItems, g.syscalls, g.directoryPaths)
			}
			results = append(results, g.summary)
		}
	}
	return results
}
