// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

type nativeWorkCase struct {
	size           uint64
	reverse, plain bool
}

func nativeWorkMeasurement(row map[string]json.RawMessage, field string) (nativeWorkCase, error) {
	var key nativeWorkCase
	incremental := field == "incremental_work"
	fields := 6
	if incremental {
		fields++
	}
	if len(row) != fields || json.Unmarshal(row[field], &key.size) != nil || (key.size != 16 && key.size != 64) {
		return key, fmt.Errorf("invalid work size or fields")
	}
	for name, flag := range map[string]*bool{"reverse": &key.reverse, "plain": &key.plain} {
		switch string(row[name]) {
		case "true":
			*flag = true
		case "false":
		default:
			return key, fmt.Errorf("invalid work %s", name)
		}
	}
	if incremental {
		return key, key.incremental(row)
	}
	var counts [3][2]uint64
	for i, field := range [...]string{"main", "head", "step_max"} {
		var pair []*uint64
		if err := json.Unmarshal(row[field], &pair); err != nil || len(pair) != 2 || pair[0] == nil || pair[1] == nil {
			return key, fmt.Errorf("invalid work %s", field)
		}
		counts[i] = [2]uint64{*pair[0], *pair[1]}
	}
	main, head, step := counts[0], counts[1], counts[2]
	if head[0] == 0 || head[0] > main[0] || head[1] == 0 || head[1] != main[1] || step[0] != 0 || step[1] == 0 || step[1] > 64 {
		return key, fmt.Errorf("invalid selection or step counts %v", counts)
	}
	return key, nil
}

func (key nativeWorkCase) incremental(row map[string]json.RawMessage) error {
	var visits uint64
	var lines []uint64
	if err := json.Unmarshal(row["visits"], &visits); err != nil || visits == 0 || visits >= 32*key.size {
		return fmt.Errorf("invalid incremental visits")
	}
	if err := json.Unmarshal(row["lines"], &lines); err != nil || len(lines) != 2 || lines[0] == 0 || lines[0] > 1<<26 || lines[1] == 0 || lines[1] > 2*lines[0] {
		return fmt.Errorf("invalid incremental line counts")
	}
	var counts [2][4][2]uint64
	for i, name := range [...]string{"main", "head"} {
		var pairs [][]uint64
		if err := json.Unmarshal(row[name], &pairs); err != nil || len(pairs) != 4 {
			return fmt.Errorf("invalid incremental %s shape", name)
		}
		for j, pair := range pairs {
			if len(pair) != 2 || pair[0] == 0 || pair[1] == 0 || max(pair[0], pair[1]) > 1<<26 {
				return fmt.Errorf("invalid incremental %s counts", name)
			}
			counts[i][j] = [2]uint64(pair)
		}
	}
	main, head := counts[0], counts[1]
	if main[0] != main[1] || head[0] != main[0] || head[1] != main[1] {
		return fmt.Errorf("inconsistent equality work")
	}
	for i := 2; i <= 3; i++ {
		minProbes, maxProbes, allocs := uint64(i), uint64(8), [2]uint64{6, 28}[i-2]
		if key.plain {
			minProbes, maxProbes, allocs = 0, 0, [2]uint64{0, 10}[i-2]
		}
		if head[i][0] < main[i][0]+minProbes || head[i][0] > main[i][0]+maxProbes || head[i][1] != main[i][1]+allocs {
			return fmt.Errorf("invalid incremental lookup work")
		}
	}
	return nil
}

func nativeObserverReports(out []byte) (map[string]map[string]bool, error) {
	lines, err := nativeJSONLines(out)
	if err != nil {
		return nil, err
	}
	controls := make(map[string]map[string]bool)
	work := make(map[nativeWorkCase]bool)
	inc := make(map[nativeWorkCase]bool)
	moves, edits := false, false
	sweep, summary, producer, copies, parsing := false, false, false, false, false
	for _, line := range lines {
		if err := nativeUniqueJSON(line); err != nil {
			return nil, err
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(line, &row); err != nil || row == nil {
			return nil, fmt.Errorf("expected observer report object")
		}
		if _, ok := row["edit_cases"]; ok {
			if edits || len(row) != 4 || string(row["edit_cases"]) != "33" || string(row["refusals"]) != "660" || string(row["builds"]) != "2" || string(row["modes"]) != "2" {
				return nil, fmt.Errorf("invalid edit coverage")
			}
			edits = true
			continue
		}
		if _, ok := row["move_cases"]; ok {
			if moves || len(row) != 5 || string(row["move_cases"]) != "14" || string(row["removed"]) != "1922" || string(row["refusals"]) != "21" || string(row["builds"]) != "2" || string(row["modes"]) != "2" {
				return nil, fmt.Errorf("invalid move coverage")
			}
			moves = true
			continue
		}
		if _, ok := row["copy_cases"]; ok {
			if copies || len(row) != 5 || string(row["copy_cases"]) != "11" || string(row["removed"]) != "1443" || string(row["refusals"]) != "17" || string(row["builds"]) != "2" || string(row["modes"]) != "2" {
				return nil, fmt.Errorf("invalid duplication coverage")
			}
			copies = true
			continue
		}
		if _, ok := row["parsing_cases"]; ok {
			if parsing || len(row) != 5 || string(row["parsing_cases"]) != "18" || string(row["refusals"]) != "17" || string(row["guards"]) != "4" || string(row["builds"]) != "2" || string(row["modes"]) != "2" {
				return nil, fmt.Errorf("invalid parsing coverage")
			}
			parsing = true
			continue
		}
		if _, ok := row["producer_cases"]; ok {
			var deletions map[string]int
			want := map[string]int{"anchor": 67, "cleanup": 63, "flags": 17, "keys": 127, "repeat": 81, "repeat-before": 85, "path": 68, "remove": 134, "value": 129, "key-change": 150, "sort": 157}
			if producer || len(row) != 8 || string(row["two_key_appends"]) != "36" || string(row["producer_cases"]) != "11" || string(row["reuse"]) != "12" || string(row["refusals"]) != "17" || string(row["admission"]) != "9" || string(row["builds"]) != "2" || string(row["modes"]) != "2" || json.Unmarshal(row["deletions"], &deletions) != nil || !reflect.DeepEqual(deletions, want) {
				return nil, fmt.Errorf("invalid producer coverage")
			}
			producer = true
			continue
		}
		if _, ok := row["incremental_cases"]; ok {
			if summary || len(row) != 3 || string(row["incremental_cases"]) != "6" || string(row["modes"]) != "2" || string(row["builds"]) != "2" {
				return nil, fmt.Errorf("invalid incremental summary")
			}
			summary = true
			continue
		}
		if row["cursor_work"] != nil || row["incremental_work"] != nil {
			matrix, field := work, "cursor_work"
			if row["incremental_work"] != nil {
				matrix, field = inc, "incremental_work"
			}
			key, err := nativeWorkMeasurement(row, field)
			if err != nil {
				return nil, err
			}
			if matrix[key] {
				return nil, fmt.Errorf("duplicate work report %+v", key)
			}
			matrix[key] = true
			continue
		}
		if _, ok := row["cursor_cases"]; ok {
			if sweep || len(row) != 4 || string(row["cursor_cases"]) != "6" || string(row["refusals"]) != "30" ||
				string(row["modes"]) != "2" || string(row["builds"]) != "2" {
				return nil, fmt.Errorf("invalid cursor sweep: %s", line)
			}
			sweep = true
			continue
		}
		var record struct {
			Case     string `json:"case"`
			Negative string `json:"negative_evidence"`
			Rejected bool   `json:"rejected"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, err
		}
		if record.Negative != "" && record.Rejected {
			if controls[record.Case] == nil {
				controls[record.Case] = make(map[string]bool)
			}
			controls[record.Case][record.Negative] = true
		}
	}
	// The only allowed keys are two sizes × two directions × two builds.
	if !edits {
		return nil, fmt.Errorf("missing edit coverage")
	}
	if !moves {
		return nil, fmt.Errorf("missing move coverage")
	}
	if !copies {
		return nil, fmt.Errorf("missing duplication coverage")
	}
	if !parsing {
		return nil, fmt.Errorf("missing parsing coverage")
	}
	if !producer {
		return nil, fmt.Errorf("missing producer coverage")
	}
	if !summary || len(inc) != 8 {
		return nil, fmt.Errorf("incremental sweep=%t, distinct work reports=%d", summary, len(inc))
	}
	if !sweep || len(work) != 8 {
		return nil, fmt.Errorf("cursor sweep=%t, distinct work reports=%d", sweep, len(work))
	}
	return controls, nil
}

func TestNativeCursorReports(t *testing.T) {
	summary := []byte("{\"cursor_cases\":6,\"refusals\":30,\"modes\":2,\"builds\":2}\n")
	var matrix bytes.Buffer
	for _, size := range []int{16, 64} {
		for _, plain := range []bool{false, true} {
			for _, reverse := range []bool{false, true} {
				fmt.Fprintf(&matrix, `{"cursor_work":%d,"plain":%t,"reverse":%t,"main":[3,4],"head":[2,4],"step_max":[0,1]}`+"\n", size, plain, reverse)
			}
		}
	}
	var extra bytes.Buffer
	extra.WriteString(`{"incremental_cases":6,"modes":2,"builds":2}` + "\n")
	for _, size := range []int{16, 64} {
		for _, plain := range []bool{false, true} {
			for _, reverse := range []bool{false, true} {
				head := "[ [7,9],[7,9],[13,26],[14,48] ]"
				if plain {
					head = "[ [7,9],[7,9],[11,20],[11,30] ]"
				}
				fmt.Fprintf(&extra, `{"incremental_work":%d,"plain":%t,"reverse":%t,"main":[[7,9],[7,9],[11,20],[11,20]],"head":%s,"lines":[10,20],"visits":9}`+"\n", size, plain, reverse, head)
			}
		}
	}
	coverage := []byte(`{"producer_cases":11,"two_key_appends":36,"reuse":12,"refusals":17,"admission":9,"modes":2,"builds":2,"deletions":{"anchor":67,"cleanup":63,"flags":17,"keys":127,"repeat":81,"repeat-before":85,"path":68,"remove":134,"value":129,"key-change":150,"sort":157}}` + "\n")
	copies := []byte(`{"copy_cases":11,"removed":1443,"refusals":17,"modes":2,"builds":2}` + "\n")
	parsing := []byte(`{"parsing_cases":18,"refusals":17,"guards":4,"modes":2,"builds":2}` + "\n")
	moves := []byte(`{"move_cases":14,"removed":1922,"refusals":21,"modes":2,"builds":2}` + "\n")
	edits := []byte(`{"edit_cases":33,"refusals":660,"builds":2,"modes":2}` + "\n")
	good := bytes.Join([][]byte{parsing, edits, moves, summary, matrix.Bytes(), extra.Bytes(), copies, coverage}, nil)
	for _, bad := range [][]byte{bytes.Replace(good, edits, nil, 1), bytes.Join([][]byte{good, edits}, nil), bytes.Replace(good, moves, nil, 1), bytes.Join([][]byte{good, moves}, nil), good[len(parsing):], bytes.Join([][]byte{good, parsing}, nil), bytes.Replace(good, copies, nil, 1), bytes.Join([][]byte{good, copies}, nil), good[:len(good)-len(coverage)], bytes.Join([][]byte{good, coverage}, nil)} {
		if _, err := nativeObserverReports(bad); err == nil {
			t.Fatal("missing or duplicate replay summary")
		}
	}
	if _, err := nativeObserverReports(good); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`"edit_cases":33`, `"edit_cases":25`}, {`"refusals":660`, `"refusals":100`},
		{`"edit_cases":33`, `"edit_cases":32`}, {`"refusals":660`, `"refusals":659`},
		{`"move_cases":14`, `"move_cases":13`}, {`"removed":1922`, `"removed":1870`}, {`"refusals":21`, `"refusals":20`},
		{`"copy_cases":11`, `"copy_cases":10`}, {`"removed":1443`, `"removed":1442`},
		{`"parsing_cases":18`, `"parsing_cases":17`},
		{`"two_key_appends":36`, `"two_key_appends":35`}, {`"producer_cases":11`, `"producer_cases":10`}, {`"reuse":12`, `"reuse":0`}, {`"repeat-before":85`, `"repeat-before":84`}, {`"repeat":81`, `"repeat":81.0`}, {`"flags":17`, `"flags":0`},
		{`"cursor_work":16`, `"cursor_work":-1`}, {`"cursor_work":16`, `"cursor_work":64`}, {"false", "null"}, {"true", "1"}, {"[3,4]", "[2]"},
		{"[3,4]", "[1,4]"}, {"[2,4]", "[2,5]"}, {"[2,4]", "[2.0,4]"}, {"[0,1]", "[null,1]"},
		{"[0,1]", "[0,65]"}, {"[0,1]", "[0,1,1]"}, {"step_max", "bogus"},
		{`"incremental_cases":6`, `"incremental_cases":5`}, {`"incremental_work":16`, `"incremental_work":64`},
		{"[13,26]", "[13,null]"}, {"[13,26]", "[12,26]"}, {"[14,48]", "[14,47]"},
		{"[10,20]", "[10,21]"}, {"[10,20]", "[10]"}, {"[11,20]", "[11,20,0]"},
		{"[7,9]", "[7,0]"}, {"[7,9]", "[7,9.0]"}, {`"visits":9`, `"visits":512`}, {"\n", "\r\n"},
	} {
		if _, err := nativeObserverReports(bytes.Replace(good, []byte(change[0]), []byte(change[1]), 1)); err == nil {
			t.Errorf("accepted report substitution %q", change)
		}
	}
	for _, bad := range [][]byte{good[:len(good)-1], append(summary, bytes.Repeat([]byte("{\"cursor_work\":-1}\n"), 8)...), matrix.Bytes(), bytes.Join([][]byte{good, extra.Bytes()}, nil), good[:bytes.LastIndexByte(good[:len(good)-1], '\n')+1]} {
		if _, err := nativeObserverReports(bad); err == nil {
			t.Error("credited incomplete report matrix")
		}
	}
}
