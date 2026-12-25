// Package cache provides a file-based cache for LLM review responses.
//
// Cache entries are keyed by a SHA-256 hash of the provider name, model, and
// redacted diff content. Each entry stores the raw LLM response string along
// with a creation timestamp and a TTL (in seconds). Expired entries are
// skipped and removed on read, and the rest of them are pruned by a write, at
// most once a day.
//
// The default cache directory is $XDG_CACHE_HOME/prism (or the OS-appropriate
// equivalent), created with 0700 permissions. Entries are written atomically
// via a 0600 temporary file and rename. All payloads stored in the cache have
// already been through secret redaction.
package cache
