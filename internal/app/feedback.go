package app

type noticeKind uint8

const (
	noticeInfo noticeKind = iota
	noticeSuccess
	noticeError
)

type feedbackState struct {
	text string
	kind noticeKind
}

func (a *App) successNotice(message string) {
	a.notice = message
	a.feedback = feedbackState{text: message, kind: noticeSuccess}
}
func (a *App) errorNotice(message string) {
	a.notice = message
	a.feedback = feedbackState{text: message, kind: noticeError}
}
