package main

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"

	"go.fuchsia.dev/infra/codifier"
)

const (
	newEdition = "edition = \"2021\""
)

func migrate_target(target string) {
	buildFile, name, err := codifier.SplitGNBuildTarget(os.Args[1], target)
	if err != nil {
		fmt.Println(err)
		return
	}

	file := codifier.NewProcFromFile(buildFile)
	p := file.ScopeNamed(name)
	if p == nil {
		fmt.Printf("    couldn't find %s\n", target)
		return
	}
	p.SetValue("edition", "\"2021\"").ApplyChanges().WriteFile().GNFormat()
}

func main() {
	if len(os.Args) < 3 {
		fmt.Println(`Usage:
	go run . $FUCHSIA_DIR clippy_targets.txt

To generate clippy_targets.txt:
	jq '.[] | .clippy' $FUCHSIA_DIR/out/default/clippy_target_mapping.json -r |
		sd '\.clippy.*' '' | sort | uniq > clippy_targets.txt`)
		return
	}

	file, err := os.Open(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()
	log.SetOutput(io.Discard)

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		target := scanner.Text()
		fmt.Printf("Migrating %s\n", target)
		migrate_target(target)
	}

	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
}
