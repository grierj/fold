package policy

func CanManageRooms(p *Person) bool { return IsAdmin(p) }

// CanChooseRoom is used after checking the right to schedule or manage
// this event. Hidden rooms are absent even when the caller knows the UID.
func CanChooseRoom(p *Person, hidden bool) bool {
	return IsAdmin(p) || (!hidden && AdultMember(p))
}

func WithdrawWhileWaiting(answer string) bool {
	return answer == AnswerGoing || answer == AnswerMaybe || answer == AnswerWaiting
}

func CanBrowseRooms(p *Person, leaderOrHost bool) bool {
	return IsAdmin(p) || AdultMember(p) && leaderOrHost
}
