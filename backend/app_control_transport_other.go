//go:build !windows && !darwin

package backend

func readControlSystemProxy(string) (string, []string, error) { return "", nil, nil }
