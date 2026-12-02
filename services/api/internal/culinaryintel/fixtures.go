package culinaryintel

import _ "embed"

// FixtureRecipesDocx is the supplied "MISE RECIPES (TO BE COMPLETED).docx",
// used by the local demo seeder and the tests. It is a chef's working
// document, not approved content.
//
//go:embed testdata/mise-recipes.docx
var FixtureRecipesDocx []byte
