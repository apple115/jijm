package review

type ReviewFreshness string

const (
	ReviewCurrent ReviewFreshness = "current"
	ReviewStale   ReviewFreshness = "stale"
	ReviewUnknown ReviewFreshness = "unknown"
)
