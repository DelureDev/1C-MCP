package developer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func updateSources() []SourceFile {
	f := extensionFiles()
	f[0].Text = strings.Replace(f[0].Text, "</Configuration>", "<ChildObjects><Catalog>ApprovalItems</Catalog><Report>ApprovalSummary</Report></ChildObjects></Configuration>", 1)
	f[1].Text += "\r\n// Reviewed extension update"
	meta := func(kind, name, id, children string) string {
		return `<MetaDataObject xmlns="` + mdNamespace + `" version="2.20"><` + kind + ` uuid="` + id + `"><Properties><Name>` + name + `</Name></Properties>` + children + `</` + kind + `></MetaDataObject>`
	}
	return append(f,
		SourceFile{Path: "Catalogs/ApprovalItems.xml", Text: meta("Catalog", "ApprovalItems", "999342fa-03cf-40b0-bab4-91c12dc58bf5", `<ChildObjects><Form>ItemForm</Form></ChildObjects>`)},
		SourceFile{Path: "Catalogs/ApprovalItems/Forms/ItemForm.xml", Text: meta("Form", "ItemForm", "999342fa-03cf-40b0-bab4-91c12dc58bf6", "")},
		SourceFile{Path: "Catalogs/ApprovalItems/Forms/ItemForm/Ext/Form.xml", Text: `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.20"><AutoCommandBar name="Bar" id="-1"/><Events><Event name="OnOpen">Open</Event></Events></Form>`},
		SourceFile{Path: "Catalogs/ApprovalItems/Forms/ItemForm/Ext/Form/Module.bsl", Text: "&НаКлиенте\nПроцедура Open(Отказ)\nКонецПроцедуры"},
		SourceFile{Path: "Reports/ApprovalSummary.xml", Text: meta("Report", "ApprovalSummary", "999342fa-03cf-40b0-bab4-91c12dc58bf7", `<ChildObjects><Template>Main</Template></ChildObjects>`)},
		SourceFile{Path: "Reports/ApprovalSummary/Templates/Main.xml", Text: meta("Template", "Main", "999342fa-03cf-40b0-bab4-91c12dc58bf8", "")},
		SourceFile{Path: "Reports/ApprovalSummary/Templates/Main/Ext/Template.xml", Text: `<DataCompositionSchema xmlns="http://v8.1c.ru/8.1/data-composition-system/schema"><dataSource><name>Source</name><dataSourceType>Local</dataSourceType></dataSource></DataCompositionSchema>`},
	)
}

func updateGrant() ExtensionUpdateGrant {
	return ExtensionUpdateGrant{Name: "Approval", UUID: "878342fa-03cf-40b0-bab4-91c12dc58bf5", SourceSHA: treeDigest(sourceTree(extensionFiles()))}
}

func TestExtensionUpdatePreservesIdentityAndAllExistingFiles(t *testing.T) {
	p, f := sourcePackage("cfe", updateSources())
	if f != nil {
		t.Fatal(f)
	}
	base, grant := sourceTree(extensionFiles()), updateGrant()
	diff, f := extensionDelta(base, p, grant)
	if f != nil || len(diff) != 9 {
		t.Fatal(diff, f)
	}
	for _, tc := range []struct {
		name   string
		change func(*projectTree, *ExtensionUpdateGrant)
	}{
		{"wrong name", func(p *projectTree, g *ExtensionUpdateGrant) { g.Name = "Other" }},
		{"wrong uuid", func(p *projectTree, g *ExtensionUpdateGrant) { g.UUID = "999342fa-03cf-40b0-bab4-91c12dc58bf5" }},
		{"stale baseline", func(p *projectTree, g *ExtensionUpdateGrant) { g.SourceSHA = sum([]byte("other")) }},
		{"removed module", func(p *projectTree, g *ExtensionUpdateGrant) {
			delete(p.Files, "CommonModules/ApprovalCheck/Ext/Module.bsl")
		}},
		{"renamed root", func(p *projectTree, g *ExtensionUpdateGrant) {
			p.Files[p.Root] = []byte(strings.Replace(string(p.Files[p.Root]), "<Name>Approval</Name>", "<Name>Other</Name>", 1))
		}},
		{"privilege metadata", func(p *projectTree, g *ExtensionUpdateGrant) { p.Files["Roles/Admin.xml"] = []byte(`<Role/>`) }},
		{"descriptor path mismatch", func(p *projectTree, g *ExtensionUpdateGrant) {
			p.Files["Catalogs/Other.xml"] = p.Files["Catalogs/ApprovalItems.xml"]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := sourcePackage("cfe", updateSources())
			g := updateGrant()
			tc.change(&q, &g)
			if _, f := extensionDelta(base, q, g); f == nil {
				t.Fatal("accepted unsafe update")
			}
		})
	}
}

func TestExtensionUpdateRejectsAdoptedParentAndGeneratedIdentityRebinding(t *testing.T) {
	const prefix = `<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" xmlns:xr="http://v8.1c.ru/8.3/xcf/readable" version="2.20">`
	const obj = `<Catalog uuid="999342fa-03cf-40b0-bab4-91c12dc58bf5"><InternalInfo><xr:GeneratedType name="CatalogObject.Items" category="Object"><xr:TypeId>999342fa-03cf-40b0-bab4-91c12dc58bf6</xr:TypeId><xr:ValueId>999342fa-03cf-40b0-bab4-91c12dc58bf7</xr:ValueId></xr:GeneratedType></InternalInfo><Properties><Name>Items</Name><ObjectBelonging>Adopted</ObjectBelonging><ExtendedConfigurationObject>999342fa-03cf-40b0-bab4-91c12dc58bf8</ExtendedConfigurationObject></Properties></Catalog>`
	before := prefix + obj + `</MetaDataObject>`
	a, f := metadataIdentities([]byte(before))
	if f != nil {
		t.Fatal(f)
	}
	for _, pair := range [][2]string{{"<Name>Items</Name>", "<Name>Other</Name>"}, {"Adopted", "Own"}, {"999342fa-03cf-40b0-bab4-91c12dc58bf8", "999342fa-03cf-40b0-bab4-91c12dc58bf9"}, {"999342fa-03cf-40b0-bab4-91c12dc58bf6", "999342fa-03cf-40b0-bab4-91c12dc58bf9"}} {
		b, f := metadataIdentities([]byte(strings.Replace(before, pair[0], pair[1], 1)))
		if f != nil || a["999342fa-03cf-40b0-bab4-91c12dc58bf5"] == b["999342fa-03cf-40b0-bab4-91c12dc58bf5"] {
			t.Fatal("rebound identity", pair, f)
		}
	}
}

type updateProbe struct {
	extensionProbe
	before, after []SourceFile
	exports       int
}

func (u *updateProbe) run(ctx context.Context, exe string, args []string, root string) (int, error) {
	if slices.Contains(args, "-Extension") && slices.Contains(args, "/DumpConfigToFiles") {
		dest := argAfter(args, "/DumpConfigToFiles")
		files := u.after
		if filepath.Base(dest) == "free" {
			return u.extensionProbe.run(ctx, exe, args, root)
		}
		if filepath.Base(dest) == "existing" {
			files = u.before
			u.exports++
		}
		if f := dumpFiles(dest, sourceTree(files)); f != nil {
			return -1, f
		}
		return 0, response(args, "0", "")
	}
	return u.extensionProbe.run(ctx, exe, args, root)
}

func TestExtensionUpdateVerifiedBuildPreviewApprovalAndApply(t *testing.T) {
	u := &updateProbe{extensionProbe: extensionProbe{compatible: true, exists: true}, before: extensionFiles(), after: updateSources()}
	e := packageEngine(t, u.run, func(o *Options) {
		o.AllowExtensions = true
		o.AllowRestore = true
		o.AllowExtensionUpdates = true
		o.ExtensionUpdates = []ExtensionUpdateGrant{updateGrant()}
	})
	s := task(t, e, "dev_snapshot", Input{})
	backup := backupFor(t, e, s)
	in := fromJob(s)
	in.Kind = "cfe"
	in.Files = u.after
	p := task(t, e, "dev_project", in)
	in = fromJob(s)
	in.Project = p.Project
	in.SourceSHA = p.SourceSHA
	b := task(t, e, "dev_build", in)
	if u.exports != 2 || b.ExtensionUUID != updateGrant().UUID || b.ExportSHA != treeDigest(sourceTree(u.after)) {
		t.Fatal(u.exports, b)
	}
	preview := call[Page](t, e, "dev_result", Input{Job: b.Job, Result: "diff"})
	if preview.Total != 9 || !slices.ContainsFunc(preview.Diff, func(c Change) bool { return c.Module == "Catalogs/ApprovalItems.xml" && c.Kind == "extension_add" }) {
		t.Fatal(preview)
	}
	in = fromJob(s)
	in.Kind = "cfe"
	in.Backup = backup.Backup
	in.Artifact = b.Artifact
	in.ArtifactSHA = b.ArtifactSHA
	prepared := task(t, e, "dev_prepare_apply", in)
	expectRequestFault(t, e, "dev_apply", Input{Target: in.Target, Workspace: in.Workspace, Revision: in.Revision, Prepared: prepared.Prepared, ApprovalSHA: prepared.ApprovalSHA}, "LOCAL_APPROVAL_REQUIRED")
	installed := task(t, e, "dev_apply", approvedInput(t, e, prepared))
	if installed.Effect != "applied" || u.exports != 3 || u.updated != 1 || installed.ExtensionUUID != updateGrant().UUID {
		t.Fatal(installed, u.exports, u.updated)
	}
}

func TestExtensionNewProjectCanBuildCatalogFormModuleAndDCS(t *testing.T) {
	u := &updateProbe{extensionProbe: extensionProbe{compatible: true}, after: updateSources()}
	e := packageEngine(t, u.run, nil)
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Kind = "cfe"
	in.Files = u.after
	p := task(t, e, "dev_project", in)
	in = fromJob(s)
	in.Project = p.Project
	in.SourceSHA = p.SourceSHA
	b := task(t, e, "dev_build", in)
	manifest := call[Page](t, e, "dev_result", Input{Job: b.Job, Result: "files"})
	if b.Effect != "built" || manifest.Total != len(u.after) || b.ExtensionUUID != updateGrant().UUID || u.updated != 0 {
		t.Fatal(b)
	}
}

func TestExtensionUpdatePreviewPaginationRetainsEveryUnicodeCharacter(t *testing.T) {
	before := sourceTree(extensionFiles())
	grant := updateGrant()
	p, _ := sourcePackage("cfe", updateSources())
	name := "CommonModules/ApprovalCheck/Ext/Module.bsl"
	p.Files[name] = []byte("//" + strings.Repeat("ё🙂<&>\r\n", 20000))
	changes, f := extensionDelta(before, p, grant)
	if f != nil {
		t.Fatal(f)
	}
	g := updateGrant()
	e := &Engine{c: config{AllowBuild: true, AllowExtensions: true, AllowRestore: true, IncludeText: true, AllowExtensionUpdates: true, ExtensionUpdates: []ExtensionUpdateGrant{g}}}
	j := record{Status: Status{Operation: "dev_build", Name: g.Name, ExtensionUUID: g.UUID, Kind: "cfe", State: "completed", Results: []string{"diff"}}, ExtensionBaseline: g.SourceSHA, Changes: changes}
	var a, b strings.Builder
	in := Input{Result: "diff", Limit: 50}
	visited := 0
	for {
		page, f := e.result(in, j)
		if f != nil {
			t.Fatal(f)
		}
		if page.Total != len(changes) {
			t.Fatal("wrong total")
		}
		for _, c := range page.Diff {
			visited++
			if c.Module == name {
				a.WriteString(c.Before)
				b.WriteString(c.After)
			}
		}
		if page.Next == 0 {
			break
		}
		if page.Next <= in.Offset {
			t.Fatal("nonprogressing preview")
		}
		in.Offset = page.Next
	}
	if visited != len(changes) || a.String() != string(before[name]) || b.String() != string(p.Files[name]) {
		t.Fatal("truncated extension preview")
	}
}

func TestExtensionUpdateRejectsStaleGrantBeforeImport(t *testing.T) {
	u := &updateProbe{extensionProbe: extensionProbe{compatible: true, exists: true}, before: extensionFiles(), after: updateSources()}
	e := packageEngine(t, u.run, func(o *Options) {
		o.AllowExtensions = true
		o.AllowRestore = true
		o.AllowExtensionUpdates = true
		g := updateGrant()
		g.SourceSHA = sum([]byte("stale"))
		o.ExtensionUpdates = []ExtensionUpdateGrant{g}
	})
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Kind = "cfe"
	in.Files = u.after
	p := task(t, e, "dev_project", in)
	in = fromJob(s)
	in.Project = p.Project
	in.SourceSHA = p.SourceSHA
	expectRequestFault(t, e, "dev_build", in, "EXTENSION_IDENTITY_MISMATCH")
	if u.imported != 0 || u.unpacked != 0 || u.updated != 0 {
		t.Fatal("changed stale extension", u)
	}
}

func TestExtensionGrantRequiresExplicitPermissionsAndUniquePinnedNames(t *testing.T) {
	g := []ExtensionUpdateGrant{updateGrant()}
	if !validExtensionUpdates(true, true, true, g) || !validExtensionUpdates(false, false, false, nil) {
		t.Fatal("valid grants rejected")
	}
	for _, v := range [][3]bool{{false, true, true}, {true, false, true}, {true, true, false}} {
		if validExtensionUpdates(v[0], v[1], v[2], g) {
			t.Fatal("implicit grant")
		}
	}
	if validExtensionUpdates(true, true, true, nil) || validExtensionUpdates(true, true, true, append(g, g[0])) {
		t.Fatal("ambiguous grant")
	}
}

// Optional read-only parser qualification against an owner's local native
// export. No vendor metadata or source is copied into repository fixtures.
func TestExtensionNativeMetadataSchema(t *testing.T) {
	file := os.Getenv("ONEC_DEV_METADATA_FIXTURE")
	if file == "" {
		t.Skip("set ONEC_DEV_METADATA_FIXTURE to a native Catalog metadata XML")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !extensionAddition("Catalogs/"+filepath.Base(file), b) {
		t.Fatal("native Catalog metadata descriptor rejected")
	}
	ids, f := metadataIdentities(b)
	if f != nil || len(ids) == 0 {
		t.Fatal("native metadata identities rejected", f)
	}
	if _, err := normalizedXML(b); err != nil {
		t.Fatal(err)
	}
	form := os.Getenv("ONEC_DEV_FORM_FIXTURE")
	if form == "" {
		return
	}
	b, err = os.ReadFile(form)
	if err != nil {
		t.Fatal(err)
	}
	if !extensionAddition("Catalogs/Native/Forms/Native/Ext/Form.xml", b) {
		t.Fatal("native form path rejected")
	}
	if _, err := normalizedXML(b); err != nil {
		t.Fatal("native form XML rejected", err)
	}
}
