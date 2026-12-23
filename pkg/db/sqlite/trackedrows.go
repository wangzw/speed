package sqlite

import (
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
)

// The optional interfaces a driver's rows may implement, mirrored without
// driver.Rows so a wrapper can embed any subset without redeclaring Columns,
// Next and Close.
type (
	rowsDatabaseTypeNamer interface {
		ColumnTypeDatabaseTypeName(int) string
	}
	rowsTypeLengther interface {
		ColumnTypeLength(int) (int64, bool)
	}
	rowsNullabler interface {
		ColumnTypeNullable(int) (bool, bool)
	}
	rowsPrecisionScaler interface {
		ColumnTypePrecisionScale(int) (int64, int64, bool)
	}
	rowsScanTyper interface {
		ColumnTypeScanType(int) reflect.Type
	}
	rowsNextResultSetter interface {
		HasNextResultSet() bool
		NextResultSet() error
	}
	rowsColumnScanner interface {
		NextRow() error
		ScanColumn(driver.ScanContext, int, any) error
	}
)

// trackedColumnScanner follows SQLite ending the transaction while a result
// set read through the Go 1.27 column scanner advances.
type trackedColumnScanner struct {
	rows driver.RowsColumnScanner
	conn *transactionConn
}

func (s trackedColumnScanner) NextRow() error {
	err := s.rows.NextRow()
	if err != nil && !errors.Is(err, io.EOF) {
		s.conn.rowsEnded(err)
	}
	return err
}

func (s trackedColumnScanner) ScanColumn(scanCtx driver.ScanContext, index int, dest any) error {
	return s.rows.ScanColumn(scanCtx, index, dest)
}

// trackedNextResultSet follows SQLite ending the transaction while a result
// set advances to another one.
type trackedNextResultSet struct {
	rows driver.RowsNextResultSet
	conn *transactionConn
}

func (n trackedNextResultSet) HasNextResultSet() bool { return n.rows.HasNextResultSet() }

func (n trackedNextResultSet) NextResultSet() error {
	err := n.rows.NextResultSet()
	if err != nil && !errors.Is(err, io.EOF) {
		n.conn.rowsEnded(err)
	}
	return err
}

const (
	rowsHasDatabaseTypeName = 1 << iota
	rowsHasTypeLength
	rowsHasNullable
	rowsHasPrecisionScale
	rowsHasScanType
	rowsHasNextResultSet
	rowsHasColumnScanner
)

// trackRows wraps a result set so an error SQLite returns while rows.Next,
// NextRow, NextResultSet or rows.Close ends the set reaches the transaction
// settlement, since the query returned before SQLite ended the transaction.
// The wrapper exposes each optional driver interface only when the driver's
// rows implement it.
func (c *transactionConn) trackRows(rows driver.Rows, err error) (driver.Rows, error) {
	if err != nil || rows == nil {
		return rows, err
	}
	base := &trackedRows{Rows: rows, conn: c}
	var mask uint8
	var dtn rowsDatabaseTypeNamer
	if v, ok := rows.(driver.RowsColumnTypeDatabaseTypeName); ok {
		dtn, mask = v, mask|rowsHasDatabaseTypeName
	}
	var length rowsTypeLengther
	if v, ok := rows.(driver.RowsColumnTypeLength); ok {
		length, mask = v, mask|rowsHasTypeLength
	}
	var nullable rowsNullabler
	if v, ok := rows.(driver.RowsColumnTypeNullable); ok {
		nullable, mask = v, mask|rowsHasNullable
	}
	var precisionScale rowsPrecisionScaler
	if v, ok := rows.(driver.RowsColumnTypePrecisionScale); ok {
		precisionScale, mask = v, mask|rowsHasPrecisionScale
	}
	var scanType rowsScanTyper
	if v, ok := rows.(driver.RowsColumnTypeScanType); ok {
		scanType, mask = v, mask|rowsHasScanType
	}
	var next rowsNextResultSetter
	if v, ok := rows.(driver.RowsNextResultSet); ok {
		next, mask = trackedNextResultSet{rows: v, conn: c}, mask|rowsHasNextResultSet
	}
	var scanner rowsColumnScanner
	if v, ok := rows.(driver.RowsColumnScanner); ok {
		scanner, mask = trackedColumnScanner{rows: v, conn: c}, mask|rowsHasColumnScanner
	}
	// One wrapper type per set of optional interfaces, because a Go type's
	// method set is fixed: a wrapper that implemented all of them would hide
	// from database/sql which ones the driver's rows actually offer.
	switch mask {
	case 0:
		return base, nil
	case 1:
		return &trackedRows1{trackedRows: base, rowsDatabaseTypeNamer: dtn}, nil
	case 2:
		return &trackedRows2{trackedRows: base, rowsTypeLengther: length}, nil
	case 3:
		return &trackedRows3{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length}, nil
	case 4:
		return &trackedRows4{trackedRows: base, rowsNullabler: nullable}, nil
	case 5:
		return &trackedRows5{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable}, nil
	case 6:
		return &trackedRows6{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable}, nil
	case 7:
		return &trackedRows7{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable}, nil
	case 8:
		return &trackedRows8{trackedRows: base, rowsPrecisionScaler: precisionScale}, nil
	case 9:
		return &trackedRows9{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale}, nil
	case 10:
		return &trackedRows10{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale}, nil
	case 11:
		return &trackedRows11{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale}, nil
	case 12:
		return &trackedRows12{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale}, nil
	case 13:
		return &trackedRows13{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale}, nil
	case 14:
		return &trackedRows14{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale}, nil
	case 15:
		return &trackedRows15{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale}, nil
	case 16:
		return &trackedRows16{trackedRows: base, rowsScanTyper: scanType}, nil
	case 17:
		return &trackedRows17{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsScanTyper: scanType}, nil
	case 18:
		return &trackedRows18{trackedRows: base, rowsTypeLengther: length, rowsScanTyper: scanType}, nil
	case 19:
		return &trackedRows19{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsScanTyper: scanType}, nil
	case 20:
		return &trackedRows20{trackedRows: base, rowsNullabler: nullable, rowsScanTyper: scanType}, nil
	case 21:
		return &trackedRows21{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsScanTyper: scanType}, nil
	case 22:
		return &trackedRows22{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType}, nil
	case 23:
		return &trackedRows23{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType}, nil
	case 24:
		return &trackedRows24{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 25:
		return &trackedRows25{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 26:
		return &trackedRows26{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 27:
		return &trackedRows27{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 28:
		return &trackedRows28{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 29:
		return &trackedRows29{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 30:
		return &trackedRows30{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 31:
		return &trackedRows31{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType}, nil
	case 32:
		return &trackedRows32{trackedRows: base, rowsNextResultSetter: next}, nil
	case 33:
		return &trackedRows33{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNextResultSetter: next}, nil
	case 34:
		return &trackedRows34{trackedRows: base, rowsTypeLengther: length, rowsNextResultSetter: next}, nil
	case 35:
		return &trackedRows35{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNextResultSetter: next}, nil
	case 36:
		return &trackedRows36{trackedRows: base, rowsNullabler: nullable, rowsNextResultSetter: next}, nil
	case 37:
		return &trackedRows37{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsNextResultSetter: next}, nil
	case 38:
		return &trackedRows38{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsNextResultSetter: next}, nil
	case 39:
		return &trackedRows39{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsNextResultSetter: next}, nil
	case 40:
		return &trackedRows40{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 41:
		return &trackedRows41{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 42:
		return &trackedRows42{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 43:
		return &trackedRows43{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 44:
		return &trackedRows44{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 45:
		return &trackedRows45{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 46:
		return &trackedRows46{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 47:
		return &trackedRows47{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next}, nil
	case 48:
		return &trackedRows48{trackedRows: base, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 49:
		return &trackedRows49{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 50:
		return &trackedRows50{trackedRows: base, rowsTypeLengther: length, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 51:
		return &trackedRows51{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 52:
		return &trackedRows52{trackedRows: base, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 53:
		return &trackedRows53{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 54:
		return &trackedRows54{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 55:
		return &trackedRows55{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 56:
		return &trackedRows56{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 57:
		return &trackedRows57{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 58:
		return &trackedRows58{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 59:
		return &trackedRows59{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 60:
		return &trackedRows60{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 61:
		return &trackedRows61{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 62:
		return &trackedRows62{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 63:
		return &trackedRows63{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next}, nil
	case 64:
		return &trackedRows64{trackedRows: base, rowsColumnScanner: scanner}, nil
	case 65:
		return &trackedRows65{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsColumnScanner: scanner}, nil
	case 66:
		return &trackedRows66{trackedRows: base, rowsTypeLengther: length, rowsColumnScanner: scanner}, nil
	case 67:
		return &trackedRows67{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsColumnScanner: scanner}, nil
	case 68:
		return &trackedRows68{trackedRows: base, rowsNullabler: nullable, rowsColumnScanner: scanner}, nil
	case 69:
		return &trackedRows69{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsColumnScanner: scanner}, nil
	case 70:
		return &trackedRows70{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsColumnScanner: scanner}, nil
	case 71:
		return &trackedRows71{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsColumnScanner: scanner}, nil
	case 72:
		return &trackedRows72{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 73:
		return &trackedRows73{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 74:
		return &trackedRows74{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 75:
		return &trackedRows75{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 76:
		return &trackedRows76{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 77:
		return &trackedRows77{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 78:
		return &trackedRows78{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 79:
		return &trackedRows79{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsColumnScanner: scanner}, nil
	case 80:
		return &trackedRows80{trackedRows: base, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 81:
		return &trackedRows81{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 82:
		return &trackedRows82{trackedRows: base, rowsTypeLengther: length, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 83:
		return &trackedRows83{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 84:
		return &trackedRows84{trackedRows: base, rowsNullabler: nullable, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 85:
		return &trackedRows85{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 86:
		return &trackedRows86{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 87:
		return &trackedRows87{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 88:
		return &trackedRows88{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 89:
		return &trackedRows89{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 90:
		return &trackedRows90{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 91:
		return &trackedRows91{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 92:
		return &trackedRows92{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 93:
		return &trackedRows93{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 94:
		return &trackedRows94{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 95:
		return &trackedRows95{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsColumnScanner: scanner}, nil
	case 96:
		return &trackedRows96{trackedRows: base, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 97:
		return &trackedRows97{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 98:
		return &trackedRows98{trackedRows: base, rowsTypeLengther: length, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 99:
		return &trackedRows99{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 100:
		return &trackedRows100{trackedRows: base, rowsNullabler: nullable, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 101:
		return &trackedRows101{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 102:
		return &trackedRows102{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 103:
		return &trackedRows103{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 104:
		return &trackedRows104{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 105:
		return &trackedRows105{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 106:
		return &trackedRows106{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 107:
		return &trackedRows107{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 108:
		return &trackedRows108{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 109:
		return &trackedRows109{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 110:
		return &trackedRows110{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 111:
		return &trackedRows111{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 112:
		return &trackedRows112{trackedRows: base, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 113:
		return &trackedRows113{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 114:
		return &trackedRows114{trackedRows: base, rowsTypeLengther: length, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 115:
		return &trackedRows115{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 116:
		return &trackedRows116{trackedRows: base, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 117:
		return &trackedRows117{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 118:
		return &trackedRows118{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 119:
		return &trackedRows119{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 120:
		return &trackedRows120{trackedRows: base, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 121:
		return &trackedRows121{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 122:
		return &trackedRows122{trackedRows: base, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 123:
		return &trackedRows123{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 124:
		return &trackedRows124{trackedRows: base, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 125:
		return &trackedRows125{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 126:
		return &trackedRows126{trackedRows: base, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	case 127:
		return &trackedRows127{trackedRows: base, rowsDatabaseTypeNamer: dtn, rowsTypeLengther: length, rowsNullabler: nullable, rowsPrecisionScaler: precisionScale, rowsScanTyper: scanType, rowsNextResultSetter: next, rowsColumnScanner: scanner}, nil
	}
	return base, nil
}

type trackedRows1 struct {
	*trackedRows
	rowsDatabaseTypeNamer
}

type trackedRows2 struct {
	*trackedRows
	rowsTypeLengther
}

type trackedRows3 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
}

type trackedRows4 struct {
	*trackedRows
	rowsNullabler
}

type trackedRows5 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
}

type trackedRows6 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
}

type trackedRows7 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
}

type trackedRows8 struct {
	*trackedRows
	rowsPrecisionScaler
}

type trackedRows9 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
}

type trackedRows10 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
}

type trackedRows11 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
}

type trackedRows12 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
}

type trackedRows13 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
}

type trackedRows14 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
}

type trackedRows15 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
}

type trackedRows16 struct {
	*trackedRows
	rowsScanTyper
}

type trackedRows17 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsScanTyper
}

type trackedRows18 struct {
	*trackedRows
	rowsTypeLengther
	rowsScanTyper
}

type trackedRows19 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsScanTyper
}

type trackedRows20 struct {
	*trackedRows
	rowsNullabler
	rowsScanTyper
}

type trackedRows21 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsScanTyper
}

type trackedRows22 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
}

type trackedRows23 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
}

type trackedRows24 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows25 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows26 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows27 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows28 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows29 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows30 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows31 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
}

type trackedRows32 struct {
	*trackedRows
	rowsNextResultSetter
}

type trackedRows33 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNextResultSetter
}

type trackedRows34 struct {
	*trackedRows
	rowsTypeLengther
	rowsNextResultSetter
}

type trackedRows35 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNextResultSetter
}

type trackedRows36 struct {
	*trackedRows
	rowsNullabler
	rowsNextResultSetter
}

type trackedRows37 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsNextResultSetter
}

type trackedRows38 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsNextResultSetter
}

type trackedRows39 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsNextResultSetter
}

type trackedRows40 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows41 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows42 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows43 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows44 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows45 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows46 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows47 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
}

type trackedRows48 struct {
	*trackedRows
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows49 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows50 struct {
	*trackedRows
	rowsTypeLengther
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows51 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows52 struct {
	*trackedRows
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows53 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows54 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows55 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows56 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows57 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows58 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows59 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows60 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows61 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows62 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows63 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
}

type trackedRows64 struct {
	*trackedRows
	rowsColumnScanner
}

type trackedRows65 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsColumnScanner
}

type trackedRows66 struct {
	*trackedRows
	rowsTypeLengther
	rowsColumnScanner
}

type trackedRows67 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsColumnScanner
}

type trackedRows68 struct {
	*trackedRows
	rowsNullabler
	rowsColumnScanner
}

type trackedRows69 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsColumnScanner
}

type trackedRows70 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsColumnScanner
}

type trackedRows71 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsColumnScanner
}

type trackedRows72 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows73 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows74 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows75 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows76 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows77 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows78 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows79 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsColumnScanner
}

type trackedRows80 struct {
	*trackedRows
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows81 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows82 struct {
	*trackedRows
	rowsTypeLengther
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows83 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows84 struct {
	*trackedRows
	rowsNullabler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows85 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows86 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows87 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows88 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows89 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows90 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows91 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows92 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows93 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows94 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows95 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsColumnScanner
}

type trackedRows96 struct {
	*trackedRows
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows97 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows98 struct {
	*trackedRows
	rowsTypeLengther
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows99 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows100 struct {
	*trackedRows
	rowsNullabler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows101 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows102 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows103 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows104 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows105 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows106 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows107 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows108 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows109 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows110 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows111 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows112 struct {
	*trackedRows
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows113 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows114 struct {
	*trackedRows
	rowsTypeLengther
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows115 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows116 struct {
	*trackedRows
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows117 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows118 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows119 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows120 struct {
	*trackedRows
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows121 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows122 struct {
	*trackedRows
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows123 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows124 struct {
	*trackedRows
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows125 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows126 struct {
	*trackedRows
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}

type trackedRows127 struct {
	*trackedRows
	rowsDatabaseTypeNamer
	rowsTypeLengther
	rowsNullabler
	rowsPrecisionScaler
	rowsScanTyper
	rowsNextResultSetter
	rowsColumnScanner
}
