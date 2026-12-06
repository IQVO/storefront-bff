package assistant

import "slices"

// The shopper's rating of one assistant turn (POST /assistant/feedback,
// docs/adr/0011).
const (
	RatingUp   = "up"
	RatingDown = "down"
)

// turnIDPrefix and turnIDHexLen are the shape of the turn ids the assistant
// mints: "turn-" and 24 lower-case hex digits (12 random bytes).
const (
	turnIDPrefix = "turn-"
	turnIDHexLen = 24
)

// NoFeedbackReason labels a rating sent without a reason.
const NoFeedbackReason = "none"

// feedbackReasons is the closed set of reasons a shopper may give. There is
// no free text on purpose: feedback is logged and counted, and the shopper's
// own words must never reach a log line or a metric label.
var feedbackReasons = []string{"wrong_product", "wrong_price_or_delivery", "unhelpful", "unsafe", "other"}

// FeedbackReasons is the closed set of reasons, in contract order.
func FeedbackReasons() []string { return slices.Clone(feedbackReasons) }

// ValidTurnID says whether id has the shape of a minted turn id.
func ValidTurnID(id string) bool {
	if len(id) != len(turnIDPrefix)+turnIDHexLen || id[:len(turnIDPrefix)] != turnIDPrefix {
		return false
	}
	for _, c := range id[len(turnIDPrefix):] {
		if !isLowerHex(c) {
			return false
		}
	}
	return true
}

func isLowerHex(c rune) bool {
	if c >= '0' && c <= '9' {
		return true
	}
	return c >= 'a' && c <= 'f'
}

// ValidateFeedback checks one rating: a minted turn id, up or down, and an
// optional reason from the closed set. The detail never echoes a sent value.
func ValidateFeedback(turnID, rating, reason string) error {
	if !ValidTurnID(turnID) {
		return invalid("turnId must be the turnId of an assistant turn (turn- and 24 lower-case hex digits)")
	}
	if rating != RatingUp && rating != RatingDown {
		return invalid("rating must be up or down")
	}
	if reason != "" && !slices.Contains(feedbackReasons, reason) {
		return invalid("reason must be one of wrong_product, wrong_price_or_delivery, unhelpful, unsafe, other")
	}
	return nil
}

// FeedbackReasonLabel is the bounded label of a reason: the reason, or none.
func FeedbackReasonLabel(reason string) string {
	if reason == "" {
		return NoFeedbackReason
	}
	return reason
}
