package developer

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadFormsAsAUnitAndVerifyAllFiles(t *testing.T) {
	for _, name := range []string{bslFile, formFile} {
		files := testExport()
		newTree := testSource("ПриОткрытии")
		newTree["Configuration.xml"] = files["Configuration.xml"]
		newTree[rootFile+".xml"] = files[rootFile+".xml"]
		if name == bslFile {
			newTree[formFile] = files[formFile]
			newTree[bslFile] = bytes.Replace(files[bslFile], []byte("= 2"), []byte("= 5"), 1)
		}
		dir := fixtureDir(t)
		paths, f := writeDelta(dir, []string{example}, files, newTree)
		if f != nil || !slices.Equal(paths, []string{formFile, bslFile}) {
			t.Fatalf("incomplete form load: %v %v", paths, f)
		}
		for _, rel := range []string{bslFile, formFile} {
			b, e := os.ReadFile(filepath.Join(dir, "delta", filepath.FromSlash(rel)))
			must(t, e)
			if !bytes.Equal(b, newTree[rel]) {
				t.Fatal("missing or wrong form component")
			}
		}
		if equalTree(files, newTree) || !equalTree(newTree, newTree) {
			t.Fatal("wrong tree comparison")
		}
		delete(newTree, name)
		if equalTree(files, newTree) {
			t.Fatal("missing file accepted")
		}
		if _, f := writeDelta(fixtureDir(t), []string{example}, files, newTree); f == nil {
			t.Fatal("allowed deleted file")
		}
	}
}
func TestDeltaCannotChangeUnlistedFiles(t *testing.T) {
	for _, key := range []string{rootFile + ".xml", "Configuration.xml", "../external.bsl"} {
		src, other := testExport(), testExport()
		other[key] = []byte("wrong")
		if _, f := writeDelta(fixtureDir(t), []string{example}, src, other); f == nil {
			t.Fatalf("loaded %s", key)
		}
	}
}

func TestNoPartialFormCommand(t *testing.T) {
	d := testDriver(t, "unit", nil)
	if _, f := d.arguments("load", "stage", []string{bslFile}); f == nil {
		t.Fatal("accepted lone BSL without its Form.xml")
	}
	if _, f := d.arguments("load", "stage", []string{formFile}); f == nil {
		t.Fatal("accepted lone Form.xml without its module")
	}
	if _, f := d.arguments("load", "stage", []string{formFile, bslFile}); f != nil {
		t.Fatal(f)
	}
}

func TestSnapshotDigestIncludesNamesBytesScopeAndImage(t *testing.T) {
	orig := testExport()
	original := treeDigest(orig)
	for _, changed := range []func(tree){
		func(t tree) { t[bslFile] = bytes.TrimPrefix(t[bslFile], []byte("\ufeff")) },
		func(t tree) { t[formFile] = append(t[formFile], '\n') },
		func(t tree) { t["other"] = t[bslFile]; delete(t, bslFile) },
		func(t tree) { delete(t, "Configuration.xml") },
	} {
		fs := testExport()
		changed(fs)
		if treeDigest(fs) == original {
			t.Fatal("revision collision")
		}
	}
	if treeDigest(testExport()) != original {
		t.Fatal("nondeterministic ordering")
	}
}
