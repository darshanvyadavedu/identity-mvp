package azure

import (
	"net/http"
	"time"
)

// httpClient is used for every Azure call. Its timeout stops a stalled Azure request
// from holding a user's upload open forever; http.DefaultClient has none.
var httpClient = &http.Client{Timeout: 60 * time.Second}
