package tools

// TrackingIDsArgs supplies arguments for the corresponding MCP tool.
type TrackingIDsArgs struct {
	Candidate string  `json:"candidate"`
	Campaign  string  `json:"campaign"`
	Label     string  `json:"label"`
	Page      *string `json:"page" description:"Continues a previous answer: pass the next value it returned, with the same filters. Leave out for the first page."`
	Limit     *int    `json:"limit" description:"Most entries to return, 1 to 500; 25 when left out."`
}

// TrackingIDArgs supplies arguments for the corresponding MCP tool.
type TrackingIDArgs struct {
	TrackingID string `json:"tracking_id" mcp:"required"`
}

// NewTrackingID is one tracking id to make.
type NewTrackingID struct {
	Candidate string `json:"candidate"`
	Label     string `json:"label"`
	Page      string `json:"page"`
}

// CreateTrackingIDsArgs supplies arguments for the corresponding MCP tool.
type CreateTrackingIDsArgs struct {
	TrackingIDs []NewTrackingID `json:"tracking_ids" mcp:"required"`
}

// EditTrackingIDArgs supplies arguments for the corresponding MCP tool.
type EditTrackingIDArgs struct {
	TrackingID string  `json:"tracking_id" mcp:"required"`
	Candidate  *string `json:"candidate"`
	Label      *string `json:"label"`
	Page       *string `json:"page"`
}

// TrackingListArgs names the tracking id whose visits or calls to list.
type TrackingListArgs struct {
	TrackingID string  `json:"tracking_id" mcp:"required"`
	Page       *string `json:"page" description:"Continues a previous answer: pass the next value it returned, with the same filters. Leave out for the first page."`
	Limit      *int    `json:"limit" description:"Most entries to return, 1 to 500; 25 when left out."`
}

// UnknownCodesArgs supplies arguments for the corresponding MCP tool.
type UnknownCodesArgs struct {
	Page  *string `json:"page" description:"Continues a previous answer: pass the next value it returned, with the same filters. Leave out for the first page."`
	Limit *int    `json:"limit" description:"Most entries to return, 1 to 500; 25 when left out."`
}

// TrackingID is a tracking id with its link, where it leads and its counts.
type TrackingID struct {
	ID              string `json:"id"`
	Code            string `json:"code"`
	Link            string `json:"link"`
	Candidate       string `json:"candidate"`
	Label           string `json:"label"`
	Page            string `json:"page"`
	LeadsTo         string `json:"leads_to"`
	PageFailing     bool   `json:"page_failing"`
	PageReason      string `json:"page_reason"`
	PageChecked     string `json:"page_checked"`
	Campaign        string `json:"campaign"`
	Piece           string `json:"piece"`
	Channel         string `json:"channel"`
	CampaignDeleted bool   `json:"campaign_deleted"`
	Created         string `json:"created"`
	CreatedBy       string `json:"created_by"`
	CreatedEmail    string `json:"created_email"`
	Visits          int    `json:"visits"`
	First           string `json:"first"`
	Last            string `json:"last"`
	Calls           int    `json:"calls"`
	Cancelled       int    `json:"cancelled"`
}

// TrackingIDList is a window of tracking ids.
type TrackingIDList struct {
	TrackingIDs []TrackingID `json:"tracking_ids"`
	Next        *string      `json:"next" description:"Present when more entries follow; pass it back as page to get them."`
}

// TrackingIDsMade holds the tracking ids one call made.
type TrackingIDsMade struct {
	TrackingIDs []TrackingID `json:"tracking_ids"`
}

// TrackingIDChange reports a tracking id mutation.
type TrackingIDChange struct {
	TrackingID TrackingID `json:"tracking_id"`
	Changed    bool       `json:"changed"`
}

// TrackingVisits is a window of a tracking id's visits.
type TrackingVisits struct {
	Visits []Visit `json:"visits"`
	Next   *string `json:"next" description:"Present when more entries follow; pass it back as page to get them."`
}

// Call is one scheduled call.
type Call struct {
	Call      string `json:"call"`
	Start     string `json:"start"`
	Confirmed string `json:"confirmed"`
	Cancelled string `json:"cancelled"`
}

// TrackingCalls is a window of a tracking id's calls.
type TrackingCalls struct {
	Calls []Call  `json:"calls"`
	Next  *string `json:"next" description:"Present when more entries follow; pass it back as page to get them."`
}

// UnknownCode is a visited code that matches no tracking id.
type UnknownCode struct {
	Code      string `json:"code"`
	Cut       bool   `json:"cut"`
	First     string `json:"first"`
	Last      string `json:"last"`
	Count     int    `json:"count"`
	UserAgent string `json:"user_agent"`
	Referrer  string `json:"referrer"`
	Address   string `json:"address"`
}

// UnknownCodes is a window of unknown codes.
type UnknownCodes struct {
	Codes []UnknownCode `json:"codes"`
	Next  *string       `json:"next" description:"Present when more entries follow; pass it back as page to get them."`
}
