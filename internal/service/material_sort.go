package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"ci-trainer/internal/fileio"
	"ci-trainer/internal/model"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

const materialSortPreferencesFile = "material-library-preferences.json"

type materialSortDirection string

const (
	materialSortAscending  materialSortDirection = "asc"
	materialSortDescending materialSortDirection = "desc"
)

type materialSortPreferences struct {
	Direction materialSortDirection `json:"direction"`
}

var (
	materialSortMu sync.Mutex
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

func nextNameRun(value string) (bool, int) {
	first, width := utf8.DecodeRuneInString(value)
	digits := unicode.Is(unicode.Nd, first)
	for index, current := range value {
		if unicode.Is(unicode.Nd, current) != digits {
			return digits, index
		}
		width = index + utf8.RuneLen(current)
	}
	return digits, width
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
	// Equal numbers use fewer leading zeroes first, so sorting is deterministic.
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

func decimalDigitValue(r rune) (int, bool) {
	if r < 0x10000 {
		ranges := unicode.Nd.R16
		index := sort.Search(len(ranges), func(i int) bool { return rune(ranges[i].Hi) >= r })
		if index < len(ranges) {
			current := ranges[index]
			start, stride := rune(current.Lo), rune(current.Stride)
			if r >= start && (r-start)%stride == 0 {
				return int(((r - start) / stride) % 10), true
			}
		}
		return 0, false
	}
	ranges := unicode.Nd.R32
	index := sort.Search(len(ranges), func(i int) bool { return rune(ranges[i].Hi) >= r })
	if index < len(ranges) {
		current := ranges[index]
		start, stride := rune(current.Lo), rune(current.Stride)
		if r >= start && (r-start)%stride == 0 {
			return int(((r - start) / stride) % 10), true
		}
	}
	return 0, false
}

func sortMaterialFolders(items []model.MaterialFolder, direction materialSortDirection) {
	nameCollator := collate.New(language.Chinese, collate.IgnoreCase)
	sort.SliceStable(items, func(i, j int) bool {
		comparison := naturalMaterialNameCompare(nameCollator, items[i].Name, items[j].Name)
		if comparison == 0 {
			return items[i].ID < items[j].ID
		}
		if direction == materialSortDescending {
			return comparison > 0
		}
		return comparison < 0
	})
}

func sortMaterials(items []model.Material, direction materialSortDirection) {
	nameCollator := collate.New(language.Chinese, collate.IgnoreCase)
	sort.SliceStable(items, func(i, j int) bool {
		comparison := naturalMaterialNameCompare(nameCollator, items[i].Name, items[j].Name)
		if comparison == 0 {
			return items[i].ID < items[j].ID
		}
		if direction == materialSortDescending {
			return comparison > 0
		}
		return comparison < 0
	})
}

func (s *MaterialService) MaterialSortOrder() string {
	materialSortMu.Lock()
	defer materialSortMu.Unlock()
	return string(s.readMaterialSortOrder())
}

func (s *MaterialService) SetMaterialSortOrder(direction string) error {
	order := materialSortDirection(strings.ToLower(strings.TrimSpace(direction)))
	if order != materialSortAscending && order != materialSortDescending {
		return errors.New("排序方向无效")
	}
	materialSortMu.Lock()
	defer materialSortMu.Unlock()
	return s.writeMaterialSortOrder(order)
}

func (s *MaterialService) readMaterialSortOrder() materialSortDirection {
	data, err := os.ReadFile(s.materialSortPreferencesPath())
	if err == nil {
		var preferences materialSortPreferences
		if err := json.Unmarshal(data, &preferences); err == nil &&
			(preferences.Direction == materialSortAscending || preferences.Direction == materialSortDescending) {
			return preferences.Direction
		}
	}
	return materialSortAscending
}

func (s *MaterialService) writeMaterialSortOrder(direction materialSortDirection) error {
	data, err := json.Marshal(materialSortPreferences{Direction: direction})
	if err != nil {
		return err
	}
	return fileio.WriteAtomic(s.materialSortPreferencesPath(), append(data, '\n'))
}

func (s *MaterialService) materialSortPreferencesPath() string {
	return filepath.Join(s.w.root, materialSortPreferencesFile)
}

// materialFolderTree returns a stable pre-order traversal. Children of every
// folder are naturally sorted in the selected direction before traversal.
func materialFolderTree(folders []model.MaterialFolder, direction materialSortDirection) []model.MaterialFolder {
	children := make(map[string][]model.MaterialFolder)
	for _, folder := range folders {
		children[folder.ParentID] = append(children[folder.ParentID], folder)
	}
	for parent := range children {
		sortMaterialFolders(children[parent], direction)
	}
	ordered := make([]model.MaterialFolder, 0, len(folders))
	visited := make(map[string]bool, len(folders))
	var appendChildren func(string)
	appendChildren = func(parentID string) {
		for _, child := range children[parentID] {
			if visited[child.ID] {
				continue
			}
			visited[child.ID] = true
			ordered = append(ordered, child)
			appendChildren(child.ID)
		}
	}
	appendChildren("")
	return ordered
}
