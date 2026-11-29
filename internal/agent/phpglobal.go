package agent

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/fsx"
)

func (w *Web) confDir(version string) string {
	return filepath.Join(w.PHPDir, version, "fpm", "conf.d")
}

func (w *Web) installedPHP(version string) ([]string, error) {
	installed := w.PHPVersions()
	if !slices.Contains(installed, version) {
		return nil, invalid("PHP %s is not installed (installed: %s)", version, strings.Join(installed, ", "))
	}
	return installed, nil
}

// GlobalPHPIni returns the settings XCP set for a PHP version (ADM-WEB-05).
func (w *Web) GlobalPHPIni(version string) (map[string]string, error) {
	if _, err := w.installedPHP(version); err != nil {
		return nil, err
	}
	root, err := fsx.OpenRoot(w.confDir(version))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile(globalIniFile, MaxManagedFileSize)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseGlobalIni(b), nil
}

// SetGlobalPHPIni writes a PHP version's settings to its FPM conf.d, checks
// the configuration and reloads that PHP-FPM; on failure the old file is
// put back. No settings removes the file.
func (w *Web) SetGlobalPHPIni(ctx context.Context, version string, ini map[string]string) (bool, error) {
	if err := CheckGlobalPHPIni(ini); err != nil {
		return false, err
	}
	installed, err := w.installedPHP(version)
	if err != nil {
		return false, err
	}
	f := managedFile{dir: w.confDir(version), name: globalIniFile, unit: fpmUnit(version)}
	if len(ini) > 0 {
		f.content = renderGlobalIni(ini)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.write(ctx, []managedFile{f}, installed)
}
