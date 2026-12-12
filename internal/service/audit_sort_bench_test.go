package service

import (
	"fmt"
	"math/rand"
	"testing"

	"ci-trainer/internal/model"
)

func benchmarkMaterials(count int) []model.Material {
	prefixes := []string{
		"CATTI 二口真题 Unit ",
		"商务会议口译 Lesson ",
		"联合国大会发言 第",
		"年度经济论坛 Session ",
		"新闻发布实训 0",
		"外交答记者问 Part ",
		"科技峰会演讲 Talk ",
		"能源与气候专题 Ch",
	}
	suffixes := []string{".mp3", ".wav", ".m4a", ".mp4"}
	rng := rand.New(rand.NewSource(20261207))
	items := make([]model.Material, count)
	for i := range count {
		prefix := prefixes[i%len(prefixes)]
		num := rng.Intn(500) + 1
		suffix := suffixes[i%len(suffixes)]
		items[i] = model.Material{
			ID:   fmt.Sprintf("%08x-0000-4000-8000-%012x", i+1, count-i),
			Name: fmt.Sprintf("%s%d 场次 %02d%s", prefix, num, rng.Intn(20), suffix),
		}
	}
	return items
}

func benchmarkNestedFolders(count, parents int) []model.MaterialFolder {
	prefixes := []string{"CATTI 真题 ", "外交专题 ", "财经峰会 ", "Unit ", "Module ", "年度回顾 "}
	rng := rand.New(rand.NewSource(20261208))
	folders := make([]model.MaterialFolder, count)
	for i := range count {
		parentID := ""
		if i >= parents/4 && parents > 0 {
			parentIdx := rng.Intn(min(i, parents))
			parentID = folders[parentIdx].ID
		}
		folders[i] = model.MaterialFolder{
			ID:       fmt.Sprintf("%08x-1111-4000-8000-%012x", i+1, i),
			ParentID: parentID,
			Name:     fmt.Sprintf("%s%d-%02d", prefixes[i%len(prefixes)], rng.Intn(100)+1, rng.Intn(15)),
		}
	}
	return folders
}

func BenchmarkMaterialNaturalSort1000(b *testing.B) {
	base := benchmarkMaterials(1000)
	work := make([]model.Material, len(base))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		copy(work, base)
		sortMaterials(work, materialSortAscending)
	}
}

func BenchmarkMaterialNaturalSort5000(b *testing.B) {
	base := benchmarkMaterials(5000)
	work := make([]model.Material, len(base))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		copy(work, base)
		sortMaterials(work, materialSortAscending)
	}
}

func BenchmarkMaterialFolderTree200(b *testing.B) {
	base := benchmarkNestedFolders(200, 50)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = materialFolderTree(base, materialSortAscending)
	}
}

func BenchmarkMaterialFolderTree1000(b *testing.B) {
	base := benchmarkNestedFolders(1000, 250)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = materialFolderTree(base, materialSortAscending)
	}
}
