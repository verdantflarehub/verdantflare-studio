package project

// PhotoTransfer holds only a user intent. The service-side consent and
// deletion authority never cross the dashboard boundary.
type PhotoTransfer struct {
	ProjectID string `json:"project_id"`
	IntentID  string `json:"intent_id"`
	WriteID   string `json:"write_id,omitempty"`
	Consent   bool   `json:"consent,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	MIME      string `json:"mime,omitempty"`
}
