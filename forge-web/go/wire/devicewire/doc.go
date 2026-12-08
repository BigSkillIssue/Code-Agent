// Package devicewire holds what Forge Web and a worker say about a device session: the offer, the
// agent's actions and the worker's answers (Python: device_wire, the same text in the host and the
// Windows worker; here one package both workers import). Every type has Validate, which checks what the
// Python model checks; json.Unmarshal fills in the Python defaults and json.Marshal writes every field.
package devicewire
