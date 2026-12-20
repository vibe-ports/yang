// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These are live-oracle requests, including existing guarded positions. Reject
// the final request before any primitive, result, snapshot or output binding.
func TestNativeDriverNodeKinds(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	driver := os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")
	if driver == "" {
		t.Skip("set native drivers")
	}
	cases, err := filepath.Glob(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "input", "*.calls"))
	if err != nil || len(cases) != 42 {
		t.Fatalf("node-kind case inventory: %d, %v", len(cases), err)
	}
	for _, file := range cases {
		script, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(file), func(t *testing.T) {
			prefixExit := 0
			if strings.HasSuffix(file, "term-reuse-target.calls") || strings.HasSuffix(file, "insert-reuse-target.calls") {
				prefixExit = 100 // EOF with a reserved reuse target, before construction.
			}
			nativeRefusalRuns(t, string(script), nativeRefusalPrefix(string(script)), prefixExit, "--read-schema")
		})
	}
}
