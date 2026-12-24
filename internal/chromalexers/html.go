// Copied from github.com/alecthomas/chroma/v2 v2.20.0 (MIT, see COPYING).

package lexers

import (
	"github.com/alecthomas/chroma/v2"
)

// HTML lexer.
var HTML = chroma.MustNewXMLLexer(embedded, "embedded/html.xml")
