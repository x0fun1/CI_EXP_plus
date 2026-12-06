package service

import (
	"path/filepath"
	"reflect"
	"testing"

	"ci-trainer/internal/model"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func TestNaturalMaterialNameSort(t *testing.T) {
	nameCollator := collate.New(language.Chinese, collate.IgnoreCase)
	if got := naturalMaterialNameCompare(nameCollator, "Unit 2.wav", "unit 10.wav"); got >= 0 {
		t.Fatalf("natural number comparison put Unit 10 first: %d", got)
	}
	if got := naturalMaterialNameCompare(nameCollator, "Unit 02.wav", "unit 2.wav"); got <= 0 {
		t.Fatalf("equal numeric values should use a deterministic leading-zero tie break: %d", got)
	}
	if got := naturalMaterialNameCompare(nameCollator, "Unit 2.wav", "unit 2.wav"); got != 0 {
		t.Fatalf("case differences should be ignored: %d", got)
	}
	if got := naturalMaterialNameCompare(nameCollator, "Unit ٢", "Unit ١٠"); got >= 0 {
		t.Fatalf("non-ASCII decimal digits were not compared naturally: %d", got)
	}
	if got := naturalMaterialNameCompare(nameCollator, "北京", "上海"); got >= 0 {
		t.Fatalf("Chinese collation should follow the configured Chinese locale: %d", got)
	}

	folders := []model.MaterialFolder{{ID: "3", Name: "Unit 10"}, {ID: "2", Name: "unit 2"}, {ID: "1", Name: "Unit 02"}}
	sortMaterialFolders(folders, materialSortAscending)
	if got, want := folderNames(folders), []string{"unit 2", "Unit 02", "Unit 10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ascending folders = %v, want %v", got, want)
	}
	sortMaterialFolders(folders, materialSortDescending)
	if got, want := folderNames(folders), []string{"Unit 10", "Unit 02", "unit 2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("descending folders = %v, want %v", got, want)
	}

	materials := []model.Material{{ID: "4", Name: "Unit 10.wav"}, {ID: "2", Name: "unit 2.wav"}, {ID: "3", Name: "Unit 02.wav"}}
	sortMaterials(materials, materialSortAscending)
	if got, want := materialNames(materials), []string{"unit 2.wav", "Unit 02.wav", "Unit 10.wav"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ascending materials = %v, want %v", got, want)
	}
	sortMaterials(materials, materialSortDescending)
	if got, want := materialNames(materials), []string{"Unit 10.wav", "Unit 02.wav", "unit 2.wav"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("descending materials = %v, want %v", got, want)
	}
}

func TestMaterialSortPreferenceSurvivesWorkspaceRestart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "portable data")
	w, err := OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	service := NewMaterialService(w)
	if got := service.MaterialSortOrder(); got != string(materialSortAscending) {
		t.Fatalf("default order = %q, want asc", got)
	}
	if err := service.SetMaterialSortOrder(" DESC "); err != nil {
		t.Fatal(err)
	}
	w.Close()

	w, err = OpenWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if got := NewMaterialService(w).MaterialSortOrder(); got != string(materialSortDescending) {
		t.Fatalf("reopened order = %q, want desc", got)
	}
	if err := NewMaterialService(w).SetMaterialSortOrder("sideways"); err == nil {
		t.Fatal("invalid sort direction was accepted")
	}
}

func folderNames(items []model.MaterialFolder) []string {
	names := make([]string, len(items))
	for i := range items {
		names[i] = items[i].Name
	}
	return names
}

func materialNames(items []model.Material) []string {
	names := make([]string, len(items))
	for i := range items {
		names[i] = items[i].Name
	}
	return names
}
