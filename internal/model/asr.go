package model

type ASRModelInfo struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Status      string               `json:"status"`
	IsActive    bool                 `json:"isActive"`
	ModelDir    string               `json:"modelDir"`
	ErrorMsg    string               `json:"errorMsg"`
	Progress    *ASRDownloadProgress `json:"progress"`
}

type ASRDownloadProgress struct {
	ModelID         string  `json:"modelId"`
	Phase           string  `json:"phase"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Percent         float64 `json:"percent"`
	BytesPerSecond  float64 `json:"bytesPerSecond"`
	ErrorMsg        string  `json:"errorMsg"`
}
