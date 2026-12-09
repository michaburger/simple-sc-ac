# Tested devices

Base stations and end-points that have been run with simple-sc-ac, with the mioty
features each one has and what was tested with it. This is a list of tests, not a
certification.

## Base stations

| Base station | Interface | Tested with simple-sc-ac |
|---|---|---|
| Weptech AVA mioty Gateway, software 4.12.1 | BSSCI 1.0, mutual TLS | connect with client certificate, uplink, deduplication over two base stations, pre-attached end-points, over-the-air attach and detach, class A downlink, downlink revoke, reconnect after a restart of simple-sc |

## End-points

Class Z end-points send uplinks only and are entered as pre-attached. Class A end-points
also receive a downlink after an uplink. "Blueprint decoding" means that simple-ac decoded
the payloads with the device's blueprint.

| End-point | mioty features | Tested with simple-sc-ac |
|---|---|---|
| STMicroelectronics NUCLEO-WL33CC (STM32WL3) | class A, over-the-air attach | uplink, deduplication over two base stations, over-the-air attach and detach, class A downlink, downlink revoke, blueprint decoding |
| Swissphone m.YON-A module | class A, over-the-air attach | uplink, deduplication over two base stations, over-the-air attach, class A downlink from 1 to 200 bytes |
| Swissphone m.YON2-C module | class A and C, over-the-air attach | uplink, over-the-air attach, class A downlink |
| OpenMioty demo kit | class Z | uplink, deduplication over two base stations |
| Arduino Nesso N1 with the OpenMioty library | class Z | uplink, deduplication over two base stations |
| SAF Aranet4 CO2 | class Z | uplink, deduplication over two base stations, blueprint decoding |
| miromico miro Insight | class Z | uplink, deduplication over two base stations, blueprint decoding |
| LANSEN Occupancy | class Z | uplink, deduplication over two base stations, blueprint decoding |
| Sentinum Apollon Q | class Z | uplink, deduplication over two base stations, blueprint decoding, continuous operation |
| Sentinum Juno TH Tilt | class Z | uplink, deduplication over two base stations, blueprint decoding |
| WIKA NETRIS1, analog input | class Z | uplink, deduplication over two base stations, blueprint decoding |
| IMST iOKE868 optical reading head | class Z, OMS over mioty | uplink, deduplication over two base stations |

Tested in December 2026.
