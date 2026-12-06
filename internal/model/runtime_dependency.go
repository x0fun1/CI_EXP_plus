package model

type RuntimeDependencyProgress struct {
	Phase           string  `json:"phase"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Percent         float64 `json:"percent"`
	BytesPerSecond  float64 `json:"bytesPerSecond"`
	ErrorMsg        string  `json:"errorMsg"`
}

type RuntimeDependencyInfo struct {
	Status      string                     `json:"status"`
	Version     string                     `json:"version"`
	FFmpegPath  string                     `json:"ffmpegPath"`
	FFprobePath string                     `json:"ffprobePath"`
	Source      string                     `json:"source"`
	Platform    string                     `json:"platform"`
	Supported   bool                       `json:"supported"`
	CanDownload bool                       `json:"canDownload"`
	ErrorMsg    string                     `json:"errorMsg"`
	Progress    *RuntimeDependencyProgress `json:"progress"`
}
