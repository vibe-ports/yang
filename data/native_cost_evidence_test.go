// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The cost counters are Go-only. Replay the byte-bearing operands through
// both native roles independently of the synthetic report refusal controls.
func TestNativeCostOperands(t *testing.T) {
	const namespaces = `parse-xml 1 <x xmlns="urn:other" xmlns:a="urn:m" xmlns:b="urn:m" xmlns:c="urn:m" xmlns:d="urn:m" xmlns:e="urn:m" xmlns:f="urn:m" xmlns:g="urn:m" xmlns:h="urn:m" xmlns:i="urn:m">a:x b:x c:x d:x e:x f:x g:x h:x i:x</x>
dup 2 1 0 0
equal 1 2 1
equal 2 1 1
`
	const collision = `context module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf-list l {type binary;}}}
parse 1 {"m:c":{"l":["QQNz1NKR","QQ==","QQNz1NKR","QQ=="]}}
print 1
equal 1 1 1
`
	for _, script := range []string{namespaces, collision} {
		rows := nativeDriver(t, script)
		plain := nativeG2Unmodified(t, script, rows)
		for _, peer := range [][]nativeDriverResult{rows, plain} {
			count := 0
			for _, row := range peer {
				switch row.Event {
				case "equal":
					if row.RC != nativeOK {
						t.Fatal("unequal cost operands")
					}
					count++
				case "public.result":
					if row.RC != nativeOK || nativeByteText(t, row.raw["json"]) != `{"m:c":{"l":["QQNz1NKR","QQ==","QQNz1NKR","QQ=="]}}` {
						t.Fatal("wrong binary sequence", row.raw["json"])
					}
					count++
				}
			}
			if count != 2 {
				t.Fatal("incomplete cost operands", count)
			}
		}
	}
}

func TestNativeCostEvidence(t *testing.T) {
	nativeCostControls(t, "CostContract", "10")
}

func TestNativeCostIsolation(t *testing.T) {
	nativeCostControls(t, "CostIsolation", "4")
}

func nativeCostControls(t *testing.T, suite, count string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "cost_test.py", suite)
	cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
	out, err := nativeCommandOutput(cmd)
	if err != nil || string(out) != "G3 evidence controls passed "+count+"\n" {
		t.Fatalf("cost evidence controls: %v %s", err, out)
	}
}
