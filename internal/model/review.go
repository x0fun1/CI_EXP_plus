package model

type ReviewProgress struct {
	SessionID         string `json:"sessionId"`
	Stage             string `json:"stage"`
	ModelID           string `json:"modelId"`
	ModelName         string `json:"modelName"`
	CompletedSegments int    `json:"completedSegments"`
	TotalSegments     int    `json:"totalSegments"`
	Percent           int    `json:"percent"`
	MergedAudioPath   string `json:"mergedAudioPath"`
	ErrorMsg          string `json:"errorMsg"`
}
