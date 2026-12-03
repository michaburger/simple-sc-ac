# End-Point Passports

An End-Point Passport is the file a manufacturer delivers with its end-points: for each
end-point its EUI, class, profile, short address and keys. The specification is
published by the [mioty Alliance](https://mioty-alliance.com). simple-ac imports these
files, stores the end-points and registers them at every connected Service Center.

In a delivered file every end-point is a record of its own, signed by the manufacturer.
The keys inside are encrypted for your Application Center. So you set up two things once
per manufacturer: the key the manufacturer encrypts for, and the key you check the
signatures with.

## 1. Create your key and send it to the manufacturer

```sh
curl -X POST localhost:8108/api/passportkeys -d '{"kid":"ac-1"}'
curl -o ac-1.pem localhost:8108/api/passportkeys/ac-1/public
```

Send `ac-1.pem` and the name `ac-1` to the manufacturer. The private key stays in
simple-ac. If you agreed on a shared AES key instead, add it as described in
[passport keys](rest-api.md#passport-keys).

## 2. Add the manufacturer's key

The manufacturer gives you a public key or a certificate authority, and its fingerprint.

```sh
curl --data-binary @acme.pem "localhost:8108/api/manufacturers?name=acme"
```

Compare the `fingerprint` in the answer with the one from the manufacturer, see
[manufacturer keys](rest-api.md#manufacturer-keys).

## 3. Import the file

```sh
curl --data-binary @passports.json "localhost:8108/api/passports?name=passports.json"
```

simple-ac checks every record on its own. It imports the good ones and tells you why it
refused the others:

```json
{
  "id": 1,
  "accepted": 2,
  "rejected": 1,
  "endPoints": [
    { "position": "passports/0", "epEui": "02-00-00-00-00-00-10-01", "result": "accepted", "signer": "acme",
      "registrations": [ { "serviceCenter": "lab", "state": "registered" } ] },
    { "position": "passports/2", "epEui": "02-00-00-00-00-00-10-03", "result": "rejected",
      "problems": [ "encKeys: no AC key with kid \"ac-2\" for RSA-OAEP-256, add it as a passport key" ] }
  ]
}
```

`GET /api/passports` lists the imports, `GET /api/passports/{id}` shows a report again.
`GET /api/endpoints/{eui}` shows an imported end-point with its passport record, without
the keys.

## What simple-ac checks

- The file and every record against the JSON Schema of the passport version.
- The signature of every record, against the manufacturer keys you added. A certificate
  that only comes with the record is never trusted.
- The signing time: not more than one hour in the future, and not older than the record
  imported before for the same end-point. A newer record replaces the end-point, an older
  one is refused.
- The fields the schema cannot check: mandatory fields per class, the key material, the
  protocol descriptor.
- An end-point that appears twice in one file is refused both times.

Fields simple-ac does not know are kept and reported as warnings.

## What goes to the Service Center

simple-ac registers the end-point with its EUI, class, profile, network key and counters.
The short address goes along only for a pre-attached end-point. Counters missing in the
passport start at 0, or stay as they were for an end-point simple-ac knew before. The
application key, the blueprint, the calibration data and the metadata stay in simple-ac.

## Test files

For test and development, simple-ac can also take keys in clear and files without
signatures. Both are off by default, see [configuration](configuration.md#passport-end-point-passport-import).

`passport-gen` makes test files with fresh keys, see [tools](tools.md#passport-gen-test-passport-files).
