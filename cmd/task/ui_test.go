package main

import "testing"

func TestResolveRenderUI(t *testing.T) {
	tests := []struct {
		name     string
		cliUI    string
		cliSet   bool
		taskfile string
		env      string
		want     string
		wantErr  bool
	}{
		{name: "default plain", cliSet: false, want: "plain"},
		{name: "taskfile tui", cliSet: false, taskfile: "tui", want: "rich"},
		{name: "env tui", cliSet: false, env: "tui", want: "rich"},
		{name: "taskfile plain", cliSet: false, taskfile: "plain", want: "plain"},
		{name: "explicit plain overrides tui", cliUI: "plain", cliSet: true, taskfile: "tui", want: "plain"},
		{name: "explicit rich overrides plain", cliUI: "rich", cliSet: true, taskfile: "plain", want: "rich"},
		{name: "invalid ui", cliUI: "both", cliSet: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveRenderUI(tt.cliUI, tt.cliSet, tt.taskfile, tt.env)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
