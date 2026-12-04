package technitium

import "encoding/json"

// envelope is the JSON wrapper on every Technitium API response.
type envelope struct {
	Status       string          `json:"status"`
	ErrorMessage string          `json:"errorMessage"`
	Response     json.RawMessage `json:"response"`
}

// loginResponse is the subset of /api/user/login that is used. The token and
// info sit next to status, not inside response.
type loginResponse struct {
	Token string `json:"token"`
	Info  struct {
		Version string `json:"version"`
	} `json:"info"`
}

// listResponse is the response of /api/zones/records/get.
type listResponse struct {
	Records []wireRecord `json:"records"`
}

type wireRecord struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	TTL      int    `json:"ttl"`
	Disabled bool   `json:"disabled"`
	RData    struct {
		IPAddress string `json:"ipAddress"`
		CNAME     string `json:"cname"`
		Text      string `json:"text"`
	} `json:"rData"`
}
