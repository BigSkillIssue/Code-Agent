// Package win holds what Forge Web and a Windows worker send each other: job offers with their build or
// pack parameters, poll requests and answers, and results (Python: forge_winworker.wire). Every type has
// Validate, which checks what the Python model checks; json.Unmarshal fills in the Python defaults and
// json.Marshal writes every field.
package win
