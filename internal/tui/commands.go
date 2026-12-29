package tui

import (
	"github.com/go-task/task/v3/taskfile/ast"
)

// TaskCommandMaps extracts the display commands and delimiter for every task
// in a Taskfile. Task core is not modified: this is a read-only view of the
// already-compiled task definitions, used by the renderer to show a task's
// steps as one logical step.
func TaskCommandMaps(tf *ast.Taskfile) (map[string][]string, map[string]string) {
	commands := make(map[string][]string)
	delims := make(map[string]string)
	if tf == nil || tf.Tasks == nil {
		return commands, delims
	}
	for _, t := range tf.Tasks.All(nil) {
		if t == nil {
			continue
		}
		name := t.Name()
		cmds := make([]string, 0, len(t.Cmds))
		continues := t.Run == "always"
		for _, c := range t.Cmds {
			if c == nil {
				continue
			}
			cmd := c.Cmd
			if cmd == "" {
				cmd = c.Task
			}
			if cmd == "" {
				continue
			}
			cmds = append(cmds, cmd)
			if c.IgnoreError || c.Defer {
				continues = true
			}
		}
		commands[name] = cmds
		if continues {
			delims[name] = ";"
		} else {
			delims[name] = "&&"
		}
	}
	return commands, delims
}
