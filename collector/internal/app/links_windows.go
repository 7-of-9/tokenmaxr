package app

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

func init() { defaultURLScheme = hkcuURLScheme{} }

// hkcuURLScheme is the current user's link registration,
// HKCU\Software\Classes\tokenmaxr, which Windows (and Chrome) read with the
// machine's.
type hkcuURLScheme struct{}

const schemeKey = `Software\Classes\` + LinkScheme

func (hkcuURLScheme) Command() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, schemeKey+`\shell\open\command`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return v, err
}

func (hkcuURLScheme) Register(command, icon string) error {
	set := func(path, name, value string) error {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.SetStringValue(name, value)
	}
	if err := set(schemeKey, "", "URL:"+LinkScheme+" link"); err != nil {
		return err
	}
	if err := set(schemeKey, "URL Protocol", ""); err != nil {
		return err
	}
	if icon != "" {
		if err := set(schemeKey+`\DefaultIcon`, "", `"`+icon+`",0`); err != nil {
			return err
		}
	}
	return set(schemeKey+`\shell\open\command`, "", command)
}

func (hkcuURLScheme) Unregister() error {
	for _, sub := range []string{`\shell\open\command`, `\shell\open`, `\shell`, `\DefaultIcon`, ``} {
		if err := registry.DeleteKey(registry.CURRENT_USER, schemeKey+sub); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	return nil
}
