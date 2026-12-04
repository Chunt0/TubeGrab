package genres

import "database/sql"

type sqlDB = sql.DB

func (d *dbT) DB() *sql.DB { return d.sqlDB }
