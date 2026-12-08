// Package wire holds the JSON types the host and Windows workers exchange with the Forge Web server,
// shaped after the schemas in forge-web/contracts (snake_case fields, the same required fields).
//
// The types live in the subpackages host, win and devicewire (one per schema group, so the Python
// names stay as they are). This package has what they share: the Validator interface, Decode and
// Encode, which read and write a message the way pydantic does (defaults for fields not sent, every
// field written), and the checks Python's validators make (Key32, EndpointOK, PlainDomain).
package wire
