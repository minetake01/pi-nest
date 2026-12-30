package tools

import (
	"testing"

	"golang.org/x/sys/windows"
)

// The code page belongs to the console, which the commands share: a command that
// changes it must not garble the output of the next.
func TestShellOutputIsReadAsUTF8WhateverTheConsoleWasSetTo(t *testing.T) {
	name, _, _ := testShell(t)
	before, err := windows.GetConsoleOutputCP()
	if err != nil {
		t.Skipf("there is no console: %v", err)
	}
	beforeInput, err := windows.GetConsoleCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.SetConsoleOutputCP(before)
		_ = windows.SetConsoleCP(beforeInput)
	})
	tool, _ := NewShellTool(name)
	env := testEnvironment(t)
	// The second line comes from another program and passes through a pipeline,
	// where PowerShell decodes and encodes it again.
	command := mustJSON(t, map[string]any{"command": `"日本語"; pwsh -NoProfile -Command "'日本語'" | ForEach-Object { $_ }; [Console]::InputEncoding.CodePage; chcp 437 | Out-Null`})
	for range 2 {
		if err := windows.SetConsoleCP(437); err != nil {
			t.Fatal(err)
		}
		if err := windows.SetConsoleOutputCP(437); err != nil {
			t.Fatal(err)
		}
		result := executeTool(t, tool, env, command)
		if result.IsError || result.Text != "日本語\n日本語\n65001" {
			t.Fatalf("result = %+v", result)
		}
	}
}
