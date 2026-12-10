// Package nvim carries the Neovim runtime directory of cairn: the Lua
// plugin under lua/cairn. cairn nvim install writes these files to
// <Data>/cairn/nvim; a clone of the repository can use this directory as is.
package nvim

import "embed"

// Files is the runtime directory (lua/cairn/*.lua), rooted at this package.
//
//go:embed lua
var Files embed.FS
