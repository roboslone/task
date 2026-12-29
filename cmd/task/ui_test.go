package main

import "testing"

func strptr(s string) *string { return &s }

func TestResolveRenderUI(t *testing.T) {
	tests := []struct {
		name     string
		cliUI    *string
		taskfile string
		env      string
		want     string
		wantErr  bool
	}{
		{name: "default plain", want: "plain"},
		{name: "taskfile tui", taskfile: "tui", want: "rich"},
		{name: "env tui", env: "tui", want: "rich"},
		{name: "taskfile plain", taskfile: "plain", want: "plain"},
		{name: "env tui beats taskfile plain", cliUI: nil, taskfile: "plain", env: "tui", want: "rich"},
		{name: "env plain beats taskfile tui", cliUI: nil, taskfile: "tui", env: "plain", want: "plain"},
		{name: "explicit plain overrides tui", cliUI: strptr("plain"), taskfile: "tui", env: "tui", want: "plain"},
		{name: "explicit rich overrides plain", cliUI: strptr("rich"), taskfile: "plain", want: "rich"},
		{name: "invalid ui", cliUI: strptr("both"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveRenderUI(tt.cliUI, tt.taskfile, tt.env)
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
