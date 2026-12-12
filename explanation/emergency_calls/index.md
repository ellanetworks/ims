# Emergency Calls

Ella IMS delivers emergency calls to a Public Safety Answering Point (PSAP), the call centre that answers them, over an emergency SIP trunk. Emergency calls are set up on the **Emergency** page of the UI, or with the [Emergency API](https://docs.ellanetworks.com/ims/reference/api/emergency/index.md).

Emergency Calls

## Recognising an emergency call

A call is an emergency call when:

- the phone marks it as one, because the number is on its emergency list; or
- the dialled number is on the emergency numbers of Ella IMS. With the `accept` action, Ella IMS handles it as an emergency call. With `alternative_service`, it asks the phone to call again as an emergency call.

When emergency calls are disabled, the phone is told to try another way, such as the circuit-switched network.

## Callers

| Caller                      | Identity sent to the PSAP                                                    |
| --------------------------- | ---------------------------------------------------------------------------- |
| Registered                  | The caller's number.                                                         |
| Emergency registration only | The caller's number.                                                         |
| Not registered              | The number and IMSI from the core, when the core gives them. Otherwise none. |

## Routing

Ella IMS takes the emergency route of the caller's cell, else the route with no cell. It tries the route's trunks in order.

## Location

The PSAP receives:

- the location of the caller's cell, from the **Cell Locations** tab; and
- any location the phone sends.

A cell without a location sends no network location. When the PSAP refuses the network location, Ella IMS retries the call without it.

## Callbacks

The PSAP can call the caller back through the emergency trunk. The callback reaches a phone only through a normal registration, not through an emergency registration.

## Records

Every emergency call leaves a [call record](https://docs.ellanetworks.com/ims/reference/api/call_records/index.md) with its service, cell, route and location. Emergency call records are kept for `emergency_days`, two years by default.
