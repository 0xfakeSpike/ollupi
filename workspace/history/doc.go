// Package history records the commit a turn started and ended on, and whether
// the tree was clean. It is best effort: a workspace that is not a git
// repository, has no commit, or is dirty is kept as an unreplayable record
// rather than failing the turn. The repository keeps the content; a snapshot
// is just the commit id.
package history
