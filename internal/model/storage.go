package model

type StorageInfo struct {
	DataDir           string `json:"dataDir"`
	LibraryDir        string `json:"libraryDir"`
	DefaultLibraryDir string `json:"defaultLibraryDir"`
	IsDefaultLibrary  bool   `json:"isDefaultLibrary"`
	LibraryBytes      int64  `json:"libraryBytes"`
	CleanupWarning    string `json:"cleanupWarning,omitempty"`
}
