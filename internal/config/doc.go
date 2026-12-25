// Package config loads and merges prism configuration from multiple sources.
//
// Precedence (highest to lowest):
//  1. CLI flags
//  2. Environment variables (PRISM_PROVIDER, PRISM_MODEL, PRISM_FAIL_ON, etc.)
//  3. Config file ($XDG_CONFIG_HOME/prism/config.json)
//  4. Built-in defaults
//
// Use [Load] to obtain a merged [Config], [Init] to write a default config
// file, and [Set] to update a single key in the config file ([Set] refuses to
// overwrite corrupt JSON config files). Optional boolean settings such as
// [CacheConfig.Enabled] and [PrivacyConfig.RedactSecrets] use *bool pointers
// (constructed with [Bool]) so explicit false overrides built-in defaults.
// Settings with a fixed set of values, such as failOn and format, are checked
// by [Load] and [SetField], so a misspelt one is an error.
package config
