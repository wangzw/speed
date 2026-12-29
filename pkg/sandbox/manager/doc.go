// Package manager implements sandbox.Sandboxes. It keeps sandbox records,
// commands, labels and slot counters in the database, serialises changes to one
// sandbox through a database-backed lease, and drives the compute instance only
// through sandbox.Runtime. The design is docs/design/modules/design-sandbox.md.
package manager
