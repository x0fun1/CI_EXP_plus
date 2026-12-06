package service

import (
	"path/filepath"
	"reflect"
	"testing"

	"ci-trainer/internal/model"
	"github.com/google/uuid"
)

func TestNestedMaterialFolderListingAndTreeOrder(t *testing.T) {
	w := testWorkspace(t, filepath.Join(t.TempDir(), "data"))
	service := NewMaterialService(w)

	unit10, err := service.CreateFolder("Unit 10")
	if err != nil {
		t.Fatal(err)
	}
	unit2, err := service.CreateFolder("Unit 2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateFolderInFolder("Part 10", unit2.ID); err != nil {
		t.Fatal(err)
	}
	child2, err := service.CreateFolderInFolder("Part 2", unit2.ID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := service.CreateFolderInFolder("中文 2", child2.ID)
	if err != nil {
		t.Fatal(err)
	}

	insertTestMaterial(t, w, "Unit 10.wav", "", "unit10.wav", false)
	insertTestMaterial(t, w, "unit 2.wav", "", "unit2.wav", false)
	insertTestMaterial(t, w, "leaf 2.wav", leaf.ID, "leaf.wav", false)

	rootListing, err := service.ListMaterialsAndFolders("")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := folderNames(rootListing.Folders), []string{"Unit 2", "Unit 10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("root folders = %v, want %v", got, want)
	}
	if got, want := materialNames(rootListing.Materials), []string{"unit 2.wav", "Unit 10.wav"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("root materials = %v, want %v", got, want)
	}
	if len(rootListing.Folders) != 2 || rootListing.Folders[0].ParentID != "" || rootListing.Folders[1].ParentID != "" {
		t.Fatalf("root parent references are wrong: %+v", rootListing.Folders)
	}

	unitListing, err := service.ListMaterialsAndFolders(unit2.ID)
	if err != nil || unitListing.Folder == nil || unitListing.Folder.ID != unit2.ID {
		t.Fatalf("nested listing: %+v, %v", unitListing, err)
	}
	if got, want := folderNames(unitListing.Folders), []string{"Part 2", "Part 10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested children = %v, want %v", got, want)
	}
	if len(unitListing.Materials) != 0 {
		t.Fatalf("unexpected direct materials in parent: %+v", unitListing.Materials)
	}

	tree, err := service.ListFolderTree()
	if err != nil {
		t.Fatal(err)
	}
	gotNames := folderNames(tree)
	wantNames := []string{"Unit 2", "Part 2", "中文 2", "Part 10", "Unit 10"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("folder tree preorder = %v, want %v", gotNames, wantNames)
	}
	for _, item := range tree {
		if item.Name == "Part 2" && item.ParentID != unit2.ID {
			t.Fatalf("nested parent id was lost: %+v", item)
		}
		if item.Name == "中文 2" && item.ParentID != child2.ID {
			t.Fatalf("deep parent id was lost: %+v", item)
		}
	}
	if err := service.SoftDeleteFolder(unit2.ID); err != nil {
		t.Fatal(err)
	}
	trash, err := service.ListTrash()
	if err != nil || len(trash.Folders) != 4 || len(trash.Materials) != 1 {
		t.Fatalf("recursive trash: folders=%d materials=%d err=%v", len(trash.Folders), len(trash.Materials), err)
	}
	if err := service.RestoreFolder(unit2.ID); err != nil {
		t.Fatal(err)
	}
	if listing, err := service.ListMaterialsAndFolders(leaf.ID); err != nil || len(listing.Materials) != 1 {
		t.Fatalf("restore did not restore descendant material: %+v, %v", listing, err)
	}
	if err := service.SoftDeleteFolder(unit2.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.PermanentDeleteFolder(unit2.ID); err != nil {
		t.Fatal(err)
	}
	if tree, err := service.ListFolderTree(); err != nil || len(tree) != 1 || tree[0].ID != unit10.ID {
		t.Fatalf("permanent recursive delete left child folders: %+v, %v", tree, err)
	}
	if err := service.SoftDeleteAllMaterials(); err != nil {
		t.Fatal(err)
	}
	if err := service.EmptyTrash(); err != nil {
		t.Fatal(err)
	}
	if tree, err := service.ListFolderTree(); err != nil || len(tree) != 0 {
		t.Fatalf("empty trash left nested folders: %+v, %v", tree, err)
	}
}

func TestMoveMaterialsIsAtomicAndKeepsStoredFiles(t *testing.T) {
	w := testWorkspace(t, filepath.Join(t.TempDir(), "data"))
	service := NewMaterialService(w)
	target, err := service.CreateFolder("目标")
	if err != nil {
		t.Fatal(err)
	}
	one := insertTestMaterial(t, w, "one.wav", "", "stored/one.wav", false)
	two := insertTestMaterial(t, w, "two.wav", "", "stored/two.wav", false)
	trashed := insertTestMaterial(t, w, "trashed.wav", "", "stored/trashed.wav", true)

	if err := service.MoveMaterials([]string{one.ID, trashed.ID}, target.ID); err == nil {
		t.Fatal("batch move accepted a trashed material")
	}
	assertFolder := func(id, want string) {
		t.Helper()
		var folderID string
		if err := w.db.QueryRow(`SELECT COALESCE(folder_id,'') FROM materials WHERE id=?`, id).Scan(&folderID); err != nil {
			t.Fatal(err)
		}
		if folderID != want {
			t.Fatalf("material %s folder_id=%q, want %q", id, folderID, want)
		}
	}
	assertFolder(one.ID, "") // The first update was rolled back with the failed second update.
	assertFolder(two.ID, "")

	if err := service.MoveMaterials([]string{one.ID, two.ID}, target.ID); err != nil {
		t.Fatal(err)
	}
	assertFolder(one.ID, target.ID)
	assertFolder(two.ID, target.ID)
	listing, err := service.ListMaterialsAndFolders(target.ID)
	if err != nil || len(listing.Materials) != 2 || listing.Folder == nil || listing.Folder.MaterialCount != 2 {
		t.Fatalf("target listing after move: %+v, %v", listing, err)
	}
	for id, wantPath := range map[string]string{one.ID: "stored/one.wav", two.ID: "stored/two.wav"} {
		var stored string
		if err := w.db.QueryRow(`SELECT stored_path FROM materials WHERE id=?`, id).Scan(&stored); err != nil || stored != wantPath {
			t.Fatalf("move changed physical locator for %s: path=%q, err=%v", id, stored, err)
		}
	}
	if err := service.MoveMaterials([]string{one.ID, two.ID}, ""); err != nil {
		t.Fatal(err)
	}
	assertFolder(one.ID, "")
	assertFolder(two.ID, "")
	if err := service.MoveMaterials([]string{one.ID, one.ID}, target.ID); err == nil {
		t.Fatal("duplicate material IDs were accepted")
	}
	if err := service.MoveMaterials(nil, target.ID); err == nil {
		t.Fatal("empty move was accepted")
	}
}

func insertTestMaterial(t *testing.T, w *Workspace, name, folderID, storedPath string, deleted bool) model.Material {
	t.Helper()
	item := model.Material{ID: uuid.NewString(), Name: name, FolderID: folderID, MediaPath: storedPath}
	deletedFlag := 0
	if deleted {
		deletedFlag = 1
	}
	_, err := w.db.Exec(`INSERT INTO materials (id,name,stored_path,legacy_external_path,media_type,folder_id,is_deleted)
		VALUES (?,?,?,'','audio',?,?)`, item.ID, item.Name, storedPath, folderID, deletedFlag)
	if err != nil {
		t.Fatal(err)
	}
	return item
}
