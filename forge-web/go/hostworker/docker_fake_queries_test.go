package hostworker_test

// What the tests ask the stand-in Docker (docker_fake_test.go) after a job: its calls, and the containers,
// networks, volumes and env files it holds.

import (
	"slices"
)

// runs are the `docker run` calls.
func (d *dockerStandIn) runs() [][]string { return d.callsOf("run") }

// callsOf are the calls whose first argument is command ("" for all).
func (d *dockerStandIn) callsOf(command string) [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var found [][]string
	for _, c := range d.calls {
		if command == "" || (len(c) > 0 && c[0] == command) {
			found = append(found, slices.Clone(c))
		}
	}
	return found
}

// called says whether this exact call was made.
func (d *dockerStandIn) called(call ...string) bool {
	return slices.ContainsFunc(d.callsOf(""), func(c []string) bool { return slices.Equal(c, call) })
}

// container is a copy of a remembered container.
func (d *dockerStandIn) container(name string) (standInContainer, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.containers[name]
	if !ok {
		return standInContainer{}, false
	}
	return *c, true
}

// running says whether the container exists and runs.
func (d *dockerStandIn) running(name string) bool {
	c, ok := d.container(name)
	return ok && c.running
}

// containerNames are the containers the stand-in holds now.
func (d *dockerStandIn) containerNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var names []string
	for _, name := range d.order {
		if _, ok := d.containers[name]; ok {
			names = append(names, name)
		}
	}
	return names
}

func (d *dockerStandIn) hasNetwork(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.networks[name] != nil
}

func (d *dockerStandIn) volumeNames() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var names []string
	for v := range d.volumes {
		names = append(names, v)
	}
	slices.Sort(names)
	return names
}

func (d *dockerStandIn) envFile(container string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.envFiles[container]
}

// argAfter is the argument after flag in call ("" when it is missing).
func argAfter(call []string, flag string) string {
	i := slices.Index(call, flag)
	if i < 0 || i+1 >= len(call) {
		return ""
	}
	return call[i+1]
}

// withLabel are the calls that carry this label value ("forge.role=build", say).
func withLabel(calls [][]string, label string) [][]string {
	var found [][]string
	for _, c := range calls {
		if slices.Contains(c, label) {
			found = append(found, c)
		}
	}
	return found
}
