package cards

// Hooks for the external tests (package cards_test).

// FailedRuleName names the counter of the fleet-wide budget of failed
// attempts; FailedLimitAnonymous and FailedLimitSignedIn are its limits for
// activation and redemption.
var (
	FailedRuleName       = ruleFailedAnonymous.Name
	FailedLimitAnonymous = failedLimitAnonymous
	FailedLimitSignedIn  = failedLimitSignedIn
)

// NewNumber returns a fresh, well-formed card number that no batch holds
// (with overwhelming probability).
func NewNumber() (string, error) { return newNumber() }
