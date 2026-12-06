// Package client declares the lower download-client values a grab produces: the
// selected submission, the client item reference and the selected member. The
// driver that speaks to a real client builds on these; this owner declares the
// shape only and performs no I/O.
package client

// Protocol is the release transport.
type Protocol string

const (
	ProtocolUsenet  Protocol = "usenet"
	ProtocolTorrent Protocol = "torrent"
)

// Submission is one selected release handed to a client after durable intent.
type Submission struct {
	ReleaseKey string   `json:"releaseKey"`
	Title      string   `json:"title"`
	Protocol   Protocol `json:"protocol"`
	ClientID   string   `json:"clientId"`
}

// ItemRef names the client item that accepted a submission.
type ItemRef struct {
	ClientID string `json:"clientId"`
	ItemID   string `json:"itemId"`
}

// SelectedMember is one member of a selected client work.
type SelectedMember struct {
	ItemRef
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
}
