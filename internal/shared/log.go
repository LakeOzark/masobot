package shared

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Log emits a structured JSON line to stdout (captured by journald).
// Replaces the v2 /tmp/*.log scatter. Always queryable.
func Log(level, component, msg string, fields map[string]any) {
	entry := map[string]any{
		"ts":        time.Now().UTC().Format(time.RFC3339Nano),
		"level":     level,
		"component": component,
		"msg":       msg,
	}
	for k, v := range fields {
		entry[k] = v
	}
	if b, err := json.Marshal(entry); err == nil {
		fmt.Fprintln(os.Stdout, string(b))
	} else {
		fmt.Fprintf(os.Stderr, "log marshal error: %v\n", err)
	}
}

func Info(component, msg string, fields map[string]any) { Log("info", component, msg, fields) }
func Warn(component, msg string, fields map[string]any) { Log("warn", component, msg, fields) }
func Err(component, msg string, fields map[string]any)  { Log("error", component, msg, fields) }
