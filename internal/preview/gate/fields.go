package gate

import "github.com/nova-desktop/nova/internal/entrance"

// What the web server and the gate say to each other over entrance.GateSocket.
// The renderers of internal/entrance use these names.
//
// For each request of a protected site, except open paths and GatePath, the
// web server asks GET CheckPath and passes on the fields of the visitor
// (Cookie, Accept, Sec-Fetch-…), without the body. Everything below GatePath
// it hands to the gate as it is, with method and body, and at sites with
// Site.Hooks everything below entrance.HookPath, too.
//
// In both cases it sets Host to the name that the visitor called and REPLACES
// FieldSite and FieldAddress, for the check also FieldMethod and FieldURI. A
// visitor who sends one of them must not get it through. It never leads a
// visitor to CheckPath, which is why that lies outside of GatePath.
//
// Answers to the check:
//
//	200  pass the request on, with entrance.UserField from AnswerName if the
//	     site has PassName (the field may be missing)
//	401  do not. If AnswerTo is there, this was a page view: answer 302 with
//	     its value as Location. Otherwise answer a plain 401.
//	else do not; answer 503
//
// The application receives neither entrance.GateCookie nor FieldToken, nor any
// other field that begins with "Nova-Gate-".
const (
	CheckPath = "/check"

	FieldSite    = "Nova-Gate-Site"    // Site.ID
	FieldMethod  = "Nova-Gate-Method"  // of the visitor's request
	FieldURI     = "Nova-Gate-Uri"     // path and query exactly as the visitor sent them
	FieldAddress = "Nova-Gate-Address" // of the visitor, without port

	// FieldToken comes from a program instead of the cookie.
	FieldToken = "Nova-Gate-Token" //nolint:gosec // a name, not a secret

	AnswerName = entrance.UserField
	AnswerTo   = "Nova-Gate-To" // path on the same site, in ASCII, safe in a Location
)
