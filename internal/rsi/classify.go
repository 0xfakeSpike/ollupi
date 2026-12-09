package rsi

import "strings"

// Class is what the next user message looks like.
type Class string

const (
	// Correction says the previous result was wrong or asks for it to change.
	Correction Class = "correction"
	// Acknowledgment accepts the result.
	Acknowledgment Class = "acknowledgment"
	// Question asks about the result without saying it is wrong.
	Question Class = "question"
	// Other is a message with no clear relation to the previous result.
	Other Class = "other"
)

var correctionMarkers = []string{
	"不对", "不是这样", "不是这个", "错了", "有问题", "还是不行", "还是不对",
	"没通过", "没成功", "没有成功", "还是失败", "重新", "改成", "应该是", "你改的",
	"修一下", "再改", "不对吧", "回退", "还原",
	"wrong", "incorrect", "not right", "doesn't work", "does not work",
	"still failing", "still fails", "not working", "that's not", "fix this",
}

var acknowledgmentMarkers = []string{
	"好", "好的", "可以", "谢谢", "收到", "没问题", "辛苦了",
	"ok", "okay", "thanks", "thank you", "great", "nice", "perfect",
}

// Classify reads a user message for the strongest relation to the turn before
// it. It is deliberately conservative: a message it cannot place is Other,
// which the labeler treats as no signal rather than as acceptance.
func Classify(text string) Class {
	s := strings.ToLower(strings.TrimSpace(text))
	s = strings.Trim(s, " \t\r\n。.!！,，、~～")
	if s == "" {
		return Other
	}
	for _, marker := range correctionMarkers {
		if strings.Contains(s, marker) {
			return Correction
		}
	}
	for _, marker := range acknowledgmentMarkers {
		if s == marker || strings.HasPrefix(s, marker+" ") || strings.HasPrefix(s, marker+"，") || strings.HasPrefix(s, marker+",") {
			return Acknowledgment
		}
	}
	if strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？") {
		return Question
	}
	return Other
}
