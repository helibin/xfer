package workflows

import (
	"embed"
	"fmt"
)

//go:embed common.sh upload.sh download.sh harbor.sh
var Scripts embed.FS

func Script(name string) ([]byte, error) {
	common, err := Scripts.ReadFile("common.sh")
	if err != nil {
		return nil, err
	}
	body, err := Scripts.ReadFile(fmt.Sprintf("%s.sh", name))
	if err != nil {
		return nil, err
	}
	return append(append([]byte{}, common...), body...), nil
}
