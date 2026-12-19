package model

import "time"

type Material struct {
	ID         string     `json:"id" db:"id"`
	Name       string     `json:"name" db:"name"`
	MediaPath  string     `json:"mediaPath"`
	MediaType  string     `json:"mediaType" db:"media_type"`
	DurationMs int64      `json:"durationMs" db:"duration_ms"`
	SizeBytes  int64      `json:"sizeBytes" db:"size_bytes"`
	FolderID   string     `json:"folderId" db:"folder_id"`
	IsDeleted  bool       `json:"isDeleted" db:"is_deleted"`
	DeletedAt  *time.Time `json:"deletedAt" db:"deleted_at"`
	CreatedAt  time.Time  `json:"createdAt" db:"created_at"`
}

type MaterialFolder struct {
	ID            string     `json:"id" db:"id"`
	Name          string     `json:"name" db:"name"`
	ParentID      string     `json:"parentId" db:"parent_id"`
	IsDeleted     bool       `json:"isDeleted" db:"is_deleted"`
	DeletedAt     *time.Time `json:"deletedAt" db:"deleted_at"`
	CreatedAt     time.Time  `json:"createdAt" db:"created_at"`
	MaterialCount int        `json:"materialCount" db:"material_count"`
	SizeBytes     int64      `json:"sizeBytes" db:"size_bytes"`
}

type PracticeActivity struct {
	Count int    `json:"count"`
	Last  string `json:"last"`
}

type MaterialListing struct {
	Activity   map[string]PracticeActivity `json:"activity"`
	Folder     *MaterialFolder             `json:"folder"`
	Folders    []MaterialFolder            `json:"folders"`
	Materials  []Material                  `json:"materials"`
	TrashCount int                         `json:"trashCount"`
}

type MaterialTrash struct {
	Folders   []MaterialFolder `json:"folders"`
	Materials []Material       `json:"materials"`
}
