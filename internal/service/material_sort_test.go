package service

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"ci-trainer/internal/model"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func naturalMaterialNameCompare(nameCollator *collate.Collator, left, right string) int {
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	for left != "" && right != "" {
		leftDigits, leftEnd := nextNameRun(left)
		rightDigits, rightEnd := nextNameRun(right)
		leftRun, rightRun := left[:leftEnd], right[:rightEnd]
		if leftDigits && rightDigits {
			if comparison := compareNaturalNumbers(leftRun, rightRun); comparison != 0 {
				return comparison
			}
		} else {
			if leftDigits != rightDigits {
				if leftDigits {
					return -1
				}
				return 1
			}
			if comparison := nameCollator.CompareString(leftRun, rightRun); comparison != 0 {
				return comparison
			}
		}
		left, right = left[leftEnd:], right[rightEnd:]
	}
	switch {
	case left == "" && right != "":
		return -1
	case left != "" && right == "":
		return 1
	default:
		return 0
	}
}

func compareNaturalNumbers(left, right string) int {
	leftSignificant, leftZeroes := normalizeNaturalDigits(left)
	rightSignificant, rightZeroes := normalizeNaturalDigits(right)
	if len(leftSignificant) < len(rightSignificant) {
		return -1
	}
	if len(leftSignificant) > len(rightSignificant) {
		return 1
	}
	if comparison := strings.Compare(string(leftSignificant), string(rightSignificant)); comparison != 0 {
		return comparison
	}
	if leftZeroes < rightZeroes {
		return -1
	}
	if leftZeroes > rightZeroes {
		return 1
	}
	return 0
}

func normalizeNaturalDigits(value string) ([]byte, int) {
	digits := make([]byte, 0, utf8.RuneCountInString(value))
	leadingZeroes := 0
	started := false
	for _, current := range value {
		digit, ok := decimalDigitValue(current)
		if !ok {
			continue
		}
		if !started && digit == 0 {
			leadingZeroes++
			continue
		}
		started = true
		digits = append(digits, byte('0'+digit))
	}
	return digits, leadingZeroes
}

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
