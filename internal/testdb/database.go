// Package testdb guards disposable MySQL fixtures before a connection is opened.
package testdb

import (
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/go-sql-driver/mysql"
)

var testName = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*_test$`)

// Parse also keeps suites that drop tables separate from the ordinary fixtures.
func Parse(dsn, suite string) (*mysql.Config, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, errors.New("invalid test DSN")
	}
	name := strings.ToLower(cfg.DBName)
	migration := strings.Contains(name, "migration")
	retention := strings.Contains(name, "retention")
	if !testName.MatchString(name) || migration != (suite == "migration") || retention != (suite == "retention") {
		return nil, errors.New("use a dedicated *_test database with the matching suite name")
	}
	if live := os.Getenv("MYSQL_DSN"); live != "" {
		app, err := mysql.ParseDSN(live)
		if err != nil || strings.EqualFold(app.DBName, cfg.DBName) {
			return nil, errors.New("cannot establish a separate test database from MYSQL_DSN")
		}
	}
	cfg.MultiStatements = false
	return cfg, nil
}

func ResetDSN(dsn, suite string) (string, error) {
	if os.Getenv("STRATA_TEST_RESET") != "1" {
		return "", errors.New("fixture reset refused: set STRATA_TEST_RESET=1 only for disposable test databases")
	}
	cfg, err := Parse(dsn, suite)
	if err != nil {
		return "", err
	}
	return cfg.FormatDSN(), nil
}
