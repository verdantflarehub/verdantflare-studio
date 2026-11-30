package desktopconnection

const WorkBuddyImageScope = "workbuddy-b01-v1"
const WorkBuddyVideoScope = "workbuddy-b02-v1"
const WorkBuddyMediaScope = "workbuddy-b03-v1"

// SupportedWorkBuddyScope admits fixed compiled business profiles, never an
// arbitrary value learned from discovery, a browser or OAuth protocol scope.
func SupportedWorkBuddyScope(scope string) bool {
	return scope == WorkBuddyImageScope || scope == WorkBuddyVideoScope || scope == WorkBuddyMediaScope
}

func (a *CredentialAuthorization) ScopeID() string {
	if a == nil || a.owner == nil {
		return ""
	}
	return a.binding.ScopeID
}
