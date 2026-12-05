package store

type RelaySettings struct {
	IP      string `json:"ip,omitempty"`
	Port    int    `json:"port,omitempty"`
	Secret  string `json:"secret,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

type RelayPeer struct {
	Address string `json:"address,omitempty"`
	Key     string `json:"key,omitempty"`
}
