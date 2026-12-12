package service

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	sortEnginePool = sync.Pool{
		New: func() any {
			return &naturalSortEngine{
				collator: collate.New(language.Chinese, collate.IgnoreCase),
			}
		},
	}
)

type naturalSortEngine struct {
	collator  *collate.Collator
	buf       collate.Buffer
	digits    []byte
	arena     []byte
	keys      []indexedNaturalKey
	runArena  []byte
	runKeys   map[string]keySpan
	permMarks []bool
}

type keySpan struct {
	start int
	end   int
}

func acquireSortEngine() *naturalSortEngine {
	return sortEnginePool.Get().(*naturalSortEngine)
}

func releaseSortEngine(engine *naturalSortEngine) {
	engine.buf.Reset()
	clear(engine.runKeys)
	engine.runArena = engine.runArena[:0]
	engine.arena = engine.arena[:0]
	engine.keys = engine.keys[:0]
	engine.permMarks = engine.permMarks[:0]
	if cap(engine.digits) > 4096 {
		engine.digits = nil
	}
	if cap(engine.arena) > 2<<20 {
		engine.arena = nil
	}
	if cap(engine.runArena) > 512<<10 {
		engine.runArena = nil
	}
	if cap(engine.keys) > 16384 {
		engine.keys = nil
	}
	if cap(engine.permMarks) > 16384 {
		engine.permMarks = nil
	}
	sortEnginePool.Put(engine)
}

func isNonASCIIDecimalDigit(r rune) bool {
	if r < 0x0660 || (r >= 0x4E00 && r <= 0x9FFF) {
		return false
	}
	return unicode.Is(unicode.Nd, r)
}

func (e *naturalSortEngine) appendCollatedRun(dst []byte, run string) []byte {
	if e.runKeys != nil {
		if span, ok := e.runKeys[run]; ok {
			return append(dst, e.runArena[span.start:span.end]...)
		}
	}
	e.buf.Reset()
	key := e.collator.KeyFromString(&e.buf, run)
	start := len(e.runArena)
	e.runArena = append(e.runArena, 0x02)
	for _, b := range key {
		if b == 0x00 {
			e.runArena = append(e.runArena, 0x00, 0x01)
		} else {
			e.runArena = append(e.runArena, b)
		}
	}
	e.runArena = append(e.runArena, 0x00, 0x00)
	span := keySpan{start: start, end: len(e.runArena)}
	if len(e.runKeys) < 4096 {
		if e.runKeys == nil {
			e.runKeys = make(map[string]keySpan, 32)
		}
		e.runKeys[run] = span
	}
	return append(dst, e.runArena[span.start:span.end]...)
}

// appendNaturalSortKey encodes a name into a prefix-free canonical byte key
// whose lexicographical byte order matches naturalMaterialNameCompare exactly:
//   - Digit run: 0x01 || uint32-BE(len(sig)) || sig('0'..'9') || uint32-BE(leadingZeroes)
//   - Text run:  0x02 || escape00(collator.KeyFromString(run)) || 0x00 0x00
func (e *naturalSortEngine) appendNaturalSortKey(dst []byte, value string) []byte {
	value = strings.TrimSpace(value)
	for value != "" {
		isDigits, end := nextNameRun(value)
		run := value[:end]
		value = value[end:]
		if isDigits {
			dst = append(dst, 0x01)
			e.digits = e.digits[:0]
			leadingZeroes := 0
			started := false
			for i := 0; i < len(run); {
				b := run[i]
				var digit int
				if b < utf8.RuneSelf {
					digit = int(b - '0')
					i++
				} else {
					r, width := utf8.DecodeRuneInString(run[i:])
					i += width
					var ok bool
					digit, ok = decimalDigitValue(r)
					if !ok {
						continue
					}
				}
				if !started && digit == 0 {
					leadingZeroes++
					continue
				}
				started = true
				e.digits = append(e.digits, byte('0'+digit))
			}
			dst = binary.BigEndian.AppendUint32(dst, uint32(len(e.digits)))
			dst = append(dst, e.digits...)
			dst = binary.BigEndian.AppendUint32(dst, uint32(leadingZeroes))
			continue
		}
		dst = e.appendCollatedRun(dst, run)
	}
	return dst
}

func nextNameRun(value string) (bool, int) {
	var digits bool
	var i int
	if b := value[0]; b < utf8.RuneSelf {
		digits = b >= '0' && b <= '9'
		i = 1
	} else {
		first, width := utf8.DecodeRuneInString(value)
		digits = isNonASCIIDecimalDigit(first)
		i = width
	}
	for i < len(value) {
		if c := value[i]; c < utf8.RuneSelf {
			if (c >= '0' && c <= '9') != digits {
				return digits, i
			}
			i++
			continue
		}
		r, width := utf8.DecodeRuneInString(value[i:])
		if isNonASCIIDecimalDigit(r) != digits {
			return digits, i
		}
		i += width
	}
	return digits, len(value)
}

func decimalDigitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	if r < 0x10000 {
		return searchDecimalRange(r, len(unicode.Nd.R16), func(i int) (rune, rune, rune) {
			entry := unicode.Nd.R16[i]
			return rune(entry.Lo), rune(entry.Hi), rune(entry.Stride)
		})
	}
	return searchDecimalRange(r, len(unicode.Nd.R32), func(i int) (rune, rune, rune) {
		entry := unicode.Nd.R32[i]
		return rune(entry.Lo), rune(entry.Hi), rune(entry.Stride)
	})
}

func searchDecimalRange(r rune, length int, at func(int) (lo, hi, stride rune)) (int, bool) {
	index := sort.Search(length, func(i int) bool {
		_, hi, _ := at(i)
		return hi >= r
	})
	if index < length {
		lo, _, stride := at(index)
		if r >= lo && (r-lo)%stride == 0 {
			return int(((r - lo) / stride) % 10), true
		}
	}
	return 0, false
}

type indexedNaturalKey struct {
	index int
	start int
	end   int
}

func (e *naturalSortEngine) buildKeys(n int, nameAt func(int) string) ([]byte, []indexedNaturalKey) {
	e.arena = e.arena[:0]
	e.keys = e.keys[:0]
	if cap(e.keys) < n {
		e.keys = make([]indexedNaturalKey, 0, n)
	}
	for i := range n {
		start := len(e.arena)
		e.arena = e.appendNaturalSortKey(e.arena, nameAt(i))
		e.keys = append(e.keys, indexedNaturalKey{index: i, start: start, end: len(e.arena)})
	}
	return e.arena, e.keys
}

func compareNaturalKeys(arena []byte, ka, kb indexedNaturalKey, idA, idB string, direction materialSortDirection) int {
	if c := bytes.Compare(arena[ka.start:ka.end], arena[kb.start:kb.end]); c != 0 {
		if direction == materialSortDescending {
			return -c
		}
		return c
	}
	if c := strings.Compare(idA, idB); c != 0 {
		return c
	}
	return ka.index - kb.index
}

func sortByNaturalName[T any](items []T, direction materialSortDirection, engine *naturalSortEngine, name func(*T) string, id func(*T) string) {
	if len(items) <= 1 {
		return
	}
	arena, keys := engine.buildKeys(len(items), func(i int) string { return name(&items[i]) })
	if len(items) == 2 {
		if compareNaturalKeys(arena, keys[0], keys[1], id(&items[0]), id(&items[1]), direction) > 0 {
			items[0], items[1] = items[1], items[0]
		}
		return
	}
	slices.SortFunc(keys, func(a, b indexedNaturalKey) int {
		return compareNaturalKeys(arena, a, b, id(&items[a.index]), id(&items[b.index]), direction)
	})
	if cap(engine.permMarks) < len(items) {
		engine.permMarks = make([]bool, len(items))
	} else {
		engine.permMarks = engine.permMarks[:len(items)]
		clear(engine.permMarks)
	}
	placed := engine.permMarks
	for i := range items {
		if placed[i] || keys[i].index == i {
			placed[i] = true
			continue
		}
		saved := items[i]
		dst := i
		for {
			src := keys[dst].index
			placed[dst] = true
			if src == i {
				items[dst] = saved
				break
			}
			items[dst] = items[src]
			dst = src
		}
	}
}

func sortMaterialFolders(items []model.MaterialFolder, direction materialSortDirection) {
	if len(items) <= 1 {
		return
	}
	engine := acquireSortEngine()
	defer releaseSortEngine(engine)
	sortByNaturalName(items, direction, engine,
		func(f *model.MaterialFolder) string { return f.Name },
		func(f *model.MaterialFolder) string { return f.ID },
	)
}

func sortMaterials(items []model.Material, direction materialSortDirection) {
	if len(items) <= 1 {
		return
	}
	engine := acquireSortEngine()
	defer releaseSortEngine(engine)
	sortByNaturalName(items, direction, engine,
		func(m *model.Material) string { return m.Name },
		func(m *model.Material) string { return m.ID },
	)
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
// Any orphaned folders or cycles not reachable from root are appended in
// deterministic natural order so no active folder is silently dropped.
func materialFolderTree(folders []model.MaterialFolder, direction materialSortDirection) []model.MaterialFolder {
	if len(folders) == 0 {
		return []model.MaterialFolder{}
	}
	engine := acquireSortEngine()
	defer releaseSortEngine(engine)

	arena, keys := engine.buildKeys(len(folders), func(i int) string { return folders[i].Name })
	compareIndex := func(a, b int) int {
		return compareNaturalKeys(arena, keys[a], keys[b], folders[a].ID, folders[b].ID, direction)
	}

	counts := make(map[string]int, len(folders)/2+1)
	for i := range folders {
		counts[folders[i].ParentID]++
	}
	backing := make([]int, len(folders))
	children := make(map[string][]int, len(counts))
	offset := 0
	for parent, count := range counts {
		children[parent] = backing[offset : offset : offset+count]
		offset += count
	}
	for i := range folders {
		p := folders[i].ParentID
		children[p] = append(children[p], i)
	}
	for _, indices := range children {
		if len(indices) > 1 {
			slices.SortFunc(indices, compareIndex)
		}
	}

	ordered := make([]model.MaterialFolder, 0, len(folders))
	visited := make(map[string]bool, len(folders))
	var appendChildren func(string)
	appendChildren = func(parentID string) {
		for _, idx := range children[parentID] {
			child := folders[idx]
			if visited[child.ID] {
				continue
			}
			visited[child.ID] = true
			ordered = append(ordered, child)
			appendChildren(child.ID)
		}
	}
	appendChildren("")
	if len(ordered) < len(folders) {
		remaining := make([]int, 0, len(folders)-len(ordered))
		for i := range folders {
			if !visited[folders[i].ID] {
				remaining = append(remaining, i)
			}
		}
		slices.SortFunc(remaining, compareIndex)
		for _, idx := range remaining {
			folder := folders[idx]
			if visited[folder.ID] {
				continue
			}
			visited[folder.ID] = true
			ordered = append(ordered, folder)
			appendChildren(folder.ID)
		}
	}
	return ordered
}
