package oms

import (
	"errors"
	"fmt"
)

// vib is what the value information block says about a record.
type vib struct {
	quantity string
	unit     string
	scale    int // the value is multiplied by 10^scale
	date     bool
	notes    []string
}

var timeUnits = [4]string{"s", "min", "h", "d"}

// readVIB reads the VIF and its VIFEs and returns the number of bytes used.
func readVIB(d []byte) (vib, int, error) {
	if len(d) == 0 {
		return vib{}, 0, errors.New("VIF missing")
	}
	vif := d[0]
	n := 1
	var vifes []byte
	ext := vif&0x80 != 0
	for ext {
		if n >= len(d) || len(vifes) >= 10 {
			return vib{}, 0, errors.New("VIFE missing")
		}
		vifes = append(vifes, d[n])
		ext = d[n]&0x80 != 0
		n++
	}
	var v vib
	rest := vifes
	switch vif {
	case 0x7C, 0xFC: // plain text unit
		if n >= len(d) || n+1+int(d[n]) > len(d) {
			return vib{}, 0, errors.New("plain text VIF too short")
		}
		l := int(d[n])
		v = vib{quantity: "plainText", unit: reversedText(d[n+1 : n+1+l])}
		n += 1 + l
	case 0x7D, 0xFD:
		if len(rest) == 0 {
			return vib{quantity: "unknown"}, n, nil
		}
		v, rest = mainExtension(rest[0]), rest[1:]
	case 0xFB:
		if len(rest) == 0 {
			return vib{quantity: "unknown"}, n, nil
		}
		v, rest = alternateExtension(rest[0]), rest[1:]
	case 0x7E, 0xFE:
		v = vib{quantity: "anyValue"}
	case 0x7F, 0xFF:
		return vib{quantity: "manufacturerSpecific", notes: hexNotes(vifes)}, n, nil
	default:
		v = primary(vif & 0x7F)
	}
	for i := 0; i < len(rest); i++ {
		e := rest[i]
		c := e & 0x7F
		switch {
		case e == 0xFC && i+1 < len(rest): // combinable extension table
			i++
			v.notes = append(v.notes, fmt.Sprintf("VIFE FC %02X", rest[i]))
		case c == 0x7F: // manufacturer specific VIFEs follow
			v.notes = append(v.notes, "manufacturer specific VIFE "+fmt.Sprint(hexNotes(rest[i:])))
			return v, n, nil
		case c >= 0x20 && c <= 0x26: // per time unit
			v.unit += "/" + [7]string{"s", "min", "h", "d", "week", "month", "year"}[c-0x20]
		case c >= 0x70 && c <= 0x77: // multiplicative correction factor
			v.scale += int(c&7) - 6
		case c == 0x7D: // multiplicative correction factor 10^3
			v.scale += 3
		default:
			v.notes = append(v.notes, fmt.Sprintf("VIFE %02X", e))
		}
	}
	return v, n, nil
}

func hexNotes(b []byte) []string {
	out := make([]string, len(b))
	for i, x := range b {
		out[i] = fmt.Sprintf("%02X", x)
	}
	return out
}

// primary is the table of primary VIFs (EN 13757-3, table 10).
func primary(c byte) vib {
	n := int(c & 7)
	nn := int(c & 3)
	switch {
	case c <= 0x07:
		return vib{quantity: "energy", unit: "Wh", scale: n - 3}
	case c <= 0x0F:
		return vib{quantity: "energy", unit: "J", scale: n}
	case c <= 0x17:
		return vib{quantity: "volume", unit: "m3", scale: n - 6}
	case c <= 0x1F:
		return vib{quantity: "mass", unit: "kg", scale: n - 3}
	case c <= 0x23:
		return vib{quantity: "onTime", unit: timeUnits[nn]}
	case c <= 0x27:
		return vib{quantity: "operatingTime", unit: timeUnits[nn]}
	case c <= 0x2F:
		return vib{quantity: "power", unit: "W", scale: n - 3}
	case c <= 0x37:
		return vib{quantity: "power", unit: "J/h", scale: n}
	case c <= 0x3F:
		return vib{quantity: "volumeFlow", unit: "m3/h", scale: n - 6}
	case c <= 0x47:
		return vib{quantity: "volumeFlow", unit: "m3/min", scale: n - 7}
	case c <= 0x4F:
		return vib{quantity: "volumeFlow", unit: "m3/s", scale: n - 9}
	case c <= 0x57:
		return vib{quantity: "massFlow", unit: "kg/h", scale: n - 3}
	case c <= 0x5B:
		return vib{quantity: "flowTemperature", unit: "°C", scale: nn - 3}
	case c <= 0x5F:
		return vib{quantity: "returnTemperature", unit: "°C", scale: nn - 3}
	case c <= 0x63:
		return vib{quantity: "temperatureDifference", unit: "K", scale: nn - 3}
	case c <= 0x67:
		return vib{quantity: "externalTemperature", unit: "°C", scale: nn - 3}
	case c <= 0x6B:
		return vib{quantity: "pressure", unit: "bar", scale: nn - 3}
	case c == 0x6C:
		return vib{quantity: "date", date: true}
	case c == 0x6D:
		return vib{quantity: "dateTime", date: true}
	case c == 0x6E:
		return vib{quantity: "hcaUnits"}
	case c >= 0x70 && c <= 0x73:
		return vib{quantity: "averagingDuration", unit: timeUnits[nn]}
	case c >= 0x74 && c <= 0x77:
		return vib{quantity: "actualityDuration", unit: timeUnits[nn]}
	case c == 0x78:
		return vib{quantity: "fabricationNumber"}
	case c == 0x79:
		return vib{quantity: "enhancedIdentification"}
	case c == 0x7A:
		return vib{quantity: "address"}
	}
	return vib{quantity: fmt.Sprintf("vif%02X", c)}
}

// mainExtension is the table of the VIF extension FD (EN 13757-3, table 14).
func mainExtension(e byte) vib {
	c := e & 0x7F
	named := map[byte]string{
		0x08: "accessNumber", 0x09: "deviceType", 0x0A: "manufacturer", 0x0B: "parameterSetIdentification",
		0x0C: "modelVersion", 0x0D: "hardwareVersion", 0x0E: "metrologyFirmwareVersion", 0x0F: "otherSoftwareVersion",
		0x10: "customerLocation", 0x11: "customer", 0x12: "accessCodeUser", 0x13: "accessCodeOperator",
		0x14: "accessCodeSystemOperator", 0x15: "accessCodeDeveloper", 0x16: "password", 0x17: "errorFlags",
		0x18: "errorMask", 0x19: "securityKey", 0x1A: "digitalOutput", 0x1B: "digitalInput", 0x1E: "retry",
		0x1F: "remoteControl", 0x20: "firstStorageForCycleStorage", 0x21: "lastStorageForCycleStorage",
		0x22: "sizeOfStorageBlock", 0x23: "descriptionOfTariffAndSubunit", 0x30: "startOfTariff",
		0x3A: "dimensionless", 0x3B: "dataContainerWmbus", 0x60: "resetCounter", 0x61: "cumulationCounter",
		0x62: "controlSignal", 0x63: "dayOfWeek", 0x64: "weekNumber", 0x65: "timePointOfDayChange",
		0x66: "stateOfParameterActivation", 0x67: "specialSupplierInformation", 0x72: "daylightSavingDeviation",
		0x73: "listeningWindowManagement", 0x75: "numberOfMeterStops", 0x76: "dataContainerManufacturer",
	}
	if q, ok := named[c]; ok {
		return vib{quantity: q}
	}
	switch {
	case c <= 0x03:
		return vib{quantity: "credit", unit: "currency", scale: int(c&3) - 3}
	case c <= 0x07:
		return vib{quantity: "debit", unit: "currency", scale: int(c&3) - 3}
	case c == 0x1C:
		return vib{quantity: "baudRate", unit: "Bd"}
	case c == 0x1D:
		return vib{quantity: "responseDelayTime", unit: "bit times"}
	case c >= 0x24 && c <= 0x29:
		return vib{quantity: "storageInterval", unit: [6]string{"s", "min", "h", "d", "month", "year"}[c-0x24]}
	case c >= 0x31 && c <= 0x33:
		return vib{quantity: "durationOfTariff", unit: [4]string{"", "min", "h", "d"}[c&3]}
	case c >= 0x34 && c <= 0x39:
		return vib{quantity: "periodOfTariff", unit: [6]string{"s", "min", "h", "d", "month", "year"}[c-0x34]}
	case c >= 0x3C && c <= 0x3F:
		return vib{quantity: "periodOfNormalDataTransmission", unit: timeUnits[c&3]}
	case c >= 0x40 && c <= 0x4F:
		return vib{quantity: "voltage", unit: "V", scale: int(c&0x0F) - 9}
	case c >= 0x50 && c <= 0x5F:
		return vib{quantity: "current", unit: "A", scale: int(c&0x0F) - 12}
	case c >= 0x68 && c <= 0x6B:
		return vib{quantity: "durationSinceLastCumulation", unit: [4]string{"h", "d", "month", "year"}[c&3]}
	case c >= 0x6C && c <= 0x6F:
		return vib{quantity: "operatingTimeBattery", unit: [4]string{"h", "d", "month", "year"}[c&3]}
	case c == 0x70:
		return vib{quantity: "dateTimeOfBatteryChange", date: true}
	case c == 0x71:
		return vib{quantity: "rfLevel", unit: "dBm"}
	case c == 0x74:
		return vib{quantity: "remainingBatteryLifetime", unit: "d"}
	}
	return vib{quantity: fmt.Sprintf("vifFD%02X", c)}
}

// alternateExtension is the table of the VIF extension FB (EN 13757-3, table 12).
func alternateExtension(e byte) vib {
	c := e & 0x7F
	f := func(q, u string, s int) vib { return vib{quantity: q, unit: u, scale: s} }
	switch c {
	case 0x00, 0x01:
		return f("energy", "Wh", int(c)+5)
	case 0x02, 0x03:
		return f("reactiveEnergy", "varh", int(c-2)+3)
	case 0x04, 0x05:
		return f("apparentEnergy", "VAh", int(c-4)+3)
	case 0x06:
		return f("coefficientOfPerformance", "", -1)
	case 0x08, 0x09:
		return f("energy", "J", int(c-8)+8)
	case 0x0C, 0x0D, 0x0E, 0x0F:
		return f("energy", "cal", int(c-0x0C)+5)
	case 0x10, 0x11:
		return f("volume", "m3", int(c-0x10)+2)
	case 0x14, 0x15, 0x16, 0x17:
		return f("reactivePower", "var", int(c-0x14))
	case 0x18, 0x19:
		return f("mass", "t", int(c-0x18)+2)
	case 0x1A, 0x1B:
		return f("relativeHumidity", "%", int(c-0x1A)-1)
	case 0x20, 0x21:
		return f("volume", "ft3", -int(c-0x20))
	case 0x23:
		return f("phaseItoU", "°", -1)
	case 0x28, 0x29:
		return f("power", "W", int(c-0x28)+5)
	case 0x2A:
		return f("phaseUtoU", "°", -1)
	case 0x2B:
		return f("phaseUtoI", "°", -1)
	case 0x2C, 0x2D, 0x2E, 0x2F:
		return f("frequency", "Hz", int(c-0x2C)-3)
	case 0x30, 0x31:
		return f("power", "J/h", int(c-0x30)+8)
	case 0x34, 0x35, 0x36, 0x37:
		return f("apparentPower", "VA", int(c-0x34))
	}
	switch {
	case c >= 0x58 && c <= 0x67:
		q := [4]string{"flowTemperature", "returnTemperature", "temperatureDifference", "externalTemperature"}[(c-0x58)/4]
		return f(q, "°F", int(c&3)-3)
	case c >= 0x68 && c <= 0x6E:
		q := [7]string{"resultingRatingFactor", "thermalOutputRatingFactor", "thermalCouplingRatingFactorOverall",
			"thermalCouplingRatingFactorRoomSide", "thermalCouplingRatingFactorHeatingSide", "lowTemperatureRatingFactor",
			"displayOutputScalingFactor"}[c-0x68]
		return f(q, "", 0)
	case c >= 0x70 && c <= 0x73:
		return f("coldWarmTemperatureLimit", "°F", int(c&3)-3)
	case c >= 0x74 && c <= 0x77:
		return f("coldWarmTemperatureLimit", "°C", int(c&3)-3)
	case c >= 0x78:
		return f("cumulativeMaximumOfActivePower", "W", int(c&7)-3)
	}
	return vib{quantity: fmt.Sprintf("vifFB%02X", c)}
}
