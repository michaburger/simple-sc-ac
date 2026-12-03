// A stand-in for the blueprint engine with the same interface, for tests of the Go side.
// It knows one rule: every uplink format reads the first byte as "first".
var MiotyALB = {
  version: 'fake',
  runSelfTest: function () { return { pass: true, failures: [] }; },
  validate: function (text) {
    var bp;
    try { bp = JSON.parse(text); } catch (e) {
      return { ok: false, findings: [{ id: 'J1', severity: 'error', message: 'not JSON' }] };
    }
    if (!bp.typeEui) return { ok: false, findings: [{ id: 'S1', severity: 'error', message: 'typeEui missing', path: '/typeEui' }] };
    return { ok: true, findings: [] };
  },
  decodeHex: function (bp, direction, formatId, hex, opts) {
    if (formatId === 99) { for (;;) {} }
    if (formatId !== 0) throw new Error('No ' + direction + ' format with id ' + formatId + ' in this blueprint');
    var first = parseInt(hex.substr(0, 2), 16);
    var scale = (opts.calibration && opts.calibration.scale) || (bp.calibration && bp.calibration.scale) || 1;
    return { ok: true, values: { first: first * scale }, findings: [] };
  }
};
