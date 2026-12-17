//go:build ignore

// Check the SVGs referenced by the project manifest and UI.
// Run from the project root: go run ./scripts/check-resources.go <resource-dir>
package main

import (
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path"
	"slices"

	"github.com/onix-engine/onix/graphics"
	graphicssvg "github.com/onix-engine/onix/graphics/codec/svg"
	"github.com/onix-engine/onix/project"
	"github.com/onix-engine/onix/resource"
	"github.com/onix-engine/onix/scene/node"
	htmlui "github.com/onix-engine/onix/ui/html"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: check-resources <packaged-resource-directory>")
	}
	manager, err := resource.OpenManager(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer manager.Close()
	if err := manager.LoadRequired(); err != nil {
		log.Fatal(err)
	}
	icons := referencedSVGs(manager)
	for _, path := range icons {
		data, err := fs.ReadFile(manager, path)
		if err != nil {
			log.Fatalf("packaged icon %s: %v", path, err)
		}
		texture, err := graphicssvg.DecodeScaled[graphicssvg.DoubleRasterScale](data, graphics.TextureOptions{})
		if err != nil {
			log.Fatalf("decode packaged icon %s: %v", path, err)
		}
		if texture == nil || !texture.Valid() {
			log.Fatalf("packaged icon %s has no valid texture", path)
		}
		texture.Dispose()
	}
	fmt.Printf("Verified %d packaged SVG icons\n", len(icons))
}

func referencedSVGs(source fs.FS) []string {
	plan, err := project.ReadCompiledProject(source)
	if err != nil {
		log.Fatal(err)
	}
	icons := make(map[string]struct{})
	add := func(name string) {
		if path.Ext(name) == ".svg" {
			icons[name] = struct{}{}
		}
	}
	add(path.Join("resources", plan.Spec.Window.Icon))
	for _, mod := range plan.Mods {
		for _, asset := range mod.Resources {
			name, err := project.ResolveModResourcePath(mod.ID, asset.Path)
			if err != nil {
				log.Fatal(err)
			}
			add(name)
			if asset.Kind != "html" {
				continue
			}
			data, err := fs.ReadFile(source, name+htmlui.CompiledDocumentSuffix)
			if err != nil {
				log.Fatal(err)
			}
			page, err := htmlui.OpenCompiledDocument(data)
			if err != nil {
				log.Fatalf("open compiled %s: %v", name, err)
			}
			var visit func(*node.Node)
			visit = func(n *node.Node) {
				if n.Data == "img" {
					add(path.Join(path.Dir(name), n.AttrValue("src")))
				}
				for _, child := range n.Children {
					visit(child)
				}
			}
			visit(page.Document)
		}
	}
	return slices.Sorted(maps.Keys(icons))
}
