# `exchange` collector

## Protocol specifications

Behind the counters, matched by counter name (background only, the collector
does not use these protocols itself):

- [`MS-ASHTTP`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-ashttp) ActiveSync over HTTP: `MSExchange ActiveSync`.
- [`MS-ASCMD`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-ascmd) ActiveSync commands: `MSExchange ActiveSync`.
- [`MS-OXCMAPIHTTP`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxcmapihttp) MAPI over HTTP: `MSExchange MapiHttp Emsmdb`.
- [`MS-OXCRPC`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxcrpc) Exchange RPC wire format: `MSExchange RpcClientAccess`.
- [`MS-OXDISCO`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxdisco) Autodiscover HTTP service: `MSExchangeAutodiscover`.
- [`MS-OXDSCLI`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxdscli) Autodiscover publishing and lookup: `MSExchangeAutodiscover`.
- [`MS-OXWAVLS`](https://learn.microsoft.com/en-us/openspecs/exchange_server_protocols/ms-oxwavls) Availability Web Service: `MSExchange Availability Service`.
