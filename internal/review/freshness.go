package review

// ReviewFreshness says whether a captured review still matches the working
// tree.
type ReviewFreshness string

const (
	ReviewCurrent ReviewFreshness = "current"
	ReviewStale   ReviewFreshness = "stale"
	ReviewUnknown ReviewFreshness = "unknown"
)
