//go:build !windows

package live

import "errors"

type NativeStore struct{}

func (NativeStore) Read(string) (Secret, error) {
	return Secret{}, errors.New("требуется Windows Credential Manager")
}
func (NativeStore) Write(string, Secret) error {
	return errors.New("требуется Windows Credential Manager")
}
func Prompt() (Secret, error) {
	return Secret{}, errors.New("требуется интерактивная консоль Windows")
}
