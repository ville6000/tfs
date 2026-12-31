package config

import (
	"errors"
	"fmt"
)

// Feature is a part of tfs that is shown, and works, only when the configuration has what it
// needs.
type Feature string

// Worklogs is logging working hours in 7pace Timetracker.
const Worklogs Feature = "worklogs"

// Require returns an error saying how to turn the feature on when it is off. No feature ("") is
// always on.
func (c *Config) Require(f Feature) error {
	switch f {
	case "":
		return nil
	case Worklogs:
		return c.requireWorklogs()
	}
	return fmt.Errorf("unknown feature %q", f)
}

// Enabled reports whether the feature is on.
func (c *Config) Enabled(f Feature) bool { return c.Require(f) == nil }

func (c *Config) requireWorklogs() error {
	collection, err := c.Get("collectionUrl")
	if err != nil {
		return err
	}
	if collection.Value == "" {
		return errors.New("no collection URL configured; run `tfs config wizard`")
	}
	if !SameCollection(collection.Value, c.Global.CollectionURL) {
		// Work item numbers mean something else in another collection.
		return fmt.Errorf("7pace is only used with the global collectionUrl, but this collection comes from %s", collection.Source)
	}
	switch c.Global.SevenPaceURL {
	case "":
		return errors.New("7pace Timetracker is not set up; run `tfs config wizard --global` to look for it, " +
			"or `tfs config set sevenPaceUrl <url>` if you know its address")
	case NoSevenPace:
		return errors.New("this server has no 7pace Timetracker; run `tfs config wizard --global` to check again")
	}
	return nil
}
