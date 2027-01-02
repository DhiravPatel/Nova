package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/nova-desktop/nova/internal/updater"
)

// keepInterface compares the interface for programs with the one of the release
// before (API-07). With -keep it stores the description of this version in the
// project, where the next one finds it; without, it demands that this was done.
// The description comes from the registered actions, so a test makes it.
func keepInterface(args []string) error {
	f := flag.NewFlagSet("interface", flag.ExitOnError)
	version := f.String("version", "", "number of the version")
	keep := f.Bool("keep", false, "store the description, before the tag is made")
	_ = f.Parse(args)
	if !updater.ValidVersion(*version) {
		return fmt.Errorf("%q is not a version", *version)
	}
	env := "NOVA_RELEASE=" + *version
	if *keep {
		env = "NOVA_KEEP_INTERFACE=" + *version
	}
	if err := command([]string{"NOVA_RELEASE=", "NOVA_KEEP_INTERFACE=", env}, "go", "test", "-count=1", "-timeout", "5m", "-run", "^TestAPI07_T06_ComparedWithTheReleaseBefore$", "./internal/modules"); err != nil {
		return errors.Join(errors.New("the interface of this version cannot be released, see above"), err)
	}
	if *keep {
		fmt.Println("kept as internal/modules/api/released/" + *version + ".json.gz; commit it before the tag")
	}
	return nil
}
