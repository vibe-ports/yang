// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
)

type nativeWorkCase struct {
	size           int
	reverse, plain bool
}

func nativeWorkMeasurement(row map[string]json.RawMessage) (nativeWorkCase, error) {
	var key nativeWorkCase
	if len(row) != 6 || json.Unmarshal(row["cursor_work"], &key.size) != nil || (key.size != 16 && key.size != 64) {
		return key, fmt.Errorf("invalid cursor work size or fields")
	}
	for name, flag := range map[string]*bool{"reverse": &key.reverse, "plain": &key.plain} {
		switch string(row[name]) {
		case "true":
			*flag = true
		case "false":
		default:
			return key, fmt.Errorf("invalid cursor work %s", name)
		}
	}
	var counts [3][2]uint64
	for i, field := range [...]string{"main", "head", "step_max"} {
		var pair []*uint64
		if err := json.Unmarshal(row[field], &pair); err != nil || len(pair) != 2 || pair[0] == nil || pair[1] == nil {
			return key, fmt.Errorf("invalid cursor work %s", field)
		}
		counts[i] = [2]uint64{*pair[0], *pair[1]}
	}
	main, head, step := counts[0], counts[1], counts[2]
	if head[0] == 0 || head[0] > main[0] || head[1] == 0 || head[1] != main[1] || step[0] != 0 || step[1] == 0 || step[1] > 64 {
		return key, fmt.Errorf("invalid selection or step counts %v", counts)
	}
	return key, nil
}

func nativeObserverReports(out []byte) (map[string]map[string]bool, error) {
	lines, err := nativeJSONLines(out)
	if err != nil {
		return nil, err
	}
	controls := make(map[string]map[string]bool)
	work := make(map[nativeWorkCase]bool)
	sweep := false
	for _, line := range lines {
		if err := nativeUniqueJSON(line); err != nil {
			return nil, err
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(line, &row); err != nil || row == nil {
			return nil, fmt.Errorf("expected observer report object")
		}
		if _, ok := row["cursor_work"]; ok {
			key, err := nativeWorkMeasurement(row)
			if err != nil {
				return nil, err
			}
			if work[key] {
				return nil, fmt.Errorf("duplicate cursor work report %+v", key)
			}
			work[key] = true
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
	good := bytes.Join([][]byte{summary, matrix.Bytes()}, nil)
	if _, err := nativeObserverReports(good); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"16", "-1"}, {"16", "64"}, {"false", "null"}, {"true", "1"}, {"[3,4]", "[2]"},
		{"[3,4]", "[1,4]"}, {"[2,4]", "[2,5]"}, {"[2,4]", "[2.0,4]"}, {"[0,1]", "[null,1]"},
		{"[0,1]", "[0,65]"}, {"[0,1]", "[0,1,1]"}, {"step_max", "bogus"}, {"\n", "\r\n"},
	} {
		if _, err := nativeObserverReports(bytes.Replace(good, []byte(change[0]), []byte(change[1]), 1)); err == nil {
			t.Errorf("accepted report substitution %q", change)
		}
	}
	for _, bad := range [][]byte{good[:len(good)-1], append(summary, bytes.Repeat([]byte("{\"cursor_work\":-1}\n"), 8)...), matrix.Bytes()} {
		if _, err := nativeObserverReports(bad); err == nil {
			t.Error("credited incomplete report matrix")
		}
	}
}
