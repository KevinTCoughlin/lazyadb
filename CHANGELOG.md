# Changelog

## [0.4.13](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.12...v0.4.13) (2026-12-31)


### Fixed

* **groups:** report missing serials once ([#160](https://github.com/KevinTCoughlin/lazyadb/issues/160)) ([62a4915](https://github.com/KevinTCoughlin/lazyadb/commit/62a491574ef6f85850ef471053c8e1fcdc06a97f))

## [0.4.12](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.11...v0.4.12) (2026-12-29)


### Fixed

* **adb:** ignore daemon startup chatter when extracting Pair/Connect errors ([#152](https://github.com/KevinTCoughlin/lazyadb/issues/152)) ([bdcea3c](https://github.com/KevinTCoughlin/lazyadb/commit/bdcea3ce006ec390b7a005b00b841c9f399617d5))
* **logbuf:** compact and clear evicted ring entries to release memory ([#153](https://github.com/KevinTCoughlin/lazyadb/issues/153)) ([7a023b6](https://github.com/KevinTCoughlin/lazyadb/commit/7a023b641c71cf27c74e8c5bde349c0cbb46f014))
* **ui:** clear stale startup failure when disconnecting a live mDNS row ([#150](https://github.com/KevinTCoughlin/lazyadb/issues/150)) ([5d8ce66](https://github.com/KevinTCoughlin/lazyadb/commit/5d8ce669146f7c08e34fe8bf36f58af2fd328955))
* **ui:** match selected device by serial in scopeTargets ([#154](https://github.com/KevinTCoughlin/lazyadb/issues/154)) ([df117c8](https://github.com/KevinTCoughlin/lazyadb/commit/df117c88a082d7cdd64edd9242d7d911d8f12013))

## [0.4.11](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.10...v0.4.11) (2026-12-29)


### Fixed

* **ui:** clear startup reconnect failure when device connects via mDNS name ([#146](https://github.com/KevinTCoughlin/lazyadb/issues/146)) ([a481d11](https://github.com/KevinTCoughlin/lazyadb/commit/a481d11ea9884f32d26650e685ed1872e6976448))
* **ui:** mark mDNS-attached known devices as attached in pairing panel ([#149](https://github.com/KevinTCoughlin/lazyadb/issues/149)) ([4958f1b](https://github.com/KevinTCoughlin/lazyadb/commit/4958f1be52cffdf3f5e60cf58477c7e5bf9e89f1))

## [0.4.10](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.9...v0.4.10) (2026-12-28)


### Fixed

* **adb:** recognize wireless devices whose mDNS name ends in (2) ([#139](https://github.com/KevinTCoughlin/lazyadb/issues/139)) [skip ci] ([96eb74c](https://github.com/KevinTCoughlin/lazyadb/commit/96eb74cd4e23ea27bbce8dce3a33069e3a2810db))
* **fleet:** don't attach a known phone twice at startup ([#140](https://github.com/KevinTCoughlin/lazyadb/issues/140)) [skip ci] ([0757256](https://github.com/KevinTCoughlin/lazyadb/commit/075725655b8f6511034aeedc1747990c451777a1))
* **mcp:** keep log messages with a carriage return in one entry ([#141](https://github.com/KevinTCoughlin/lazyadb/issues/141)) [skip ci] ([ee37767](https://github.com/KevinTCoughlin/lazyadb/commit/ee37767c8abef2910dc8b35b4648253ae70a5020))
* **ui:** count group property reads once per device ([#136](https://github.com/KevinTCoughlin/lazyadb/issues/136)) ([603dbca](https://github.com/KevinTCoughlin/lazyadb/commit/603dbca32c7cef5f6163eeca06903b1cf74b1cd1))
* **ui:** keep screenshot dir visible in narrow prompts ([#138](https://github.com/KevinTCoughlin/lazyadb/issues/138)) ([3d9003e](https://github.com/KevinTCoughlin/lazyadb/commit/3d9003ee5f3f41915862476fa260e65a59a65a8b))

## [0.4.9](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.8...v0.4.9) (2026-12-28)


### Fixed

* **ui:** deduplicate serials in scopeTargets and prefer online row in modelOf ([#134](https://github.com/KevinTCoughlin/lazyadb/issues/134)) ([2f489fa](https://github.com/KevinTCoughlin/lazyadb/commit/2f489fa825eea3cd024da461e3dacfb3032a5bb0))
* **ui:** keep the APK path visible in narrow install prompts ([#132](https://github.com/KevinTCoughlin/lazyadb/issues/132)) ([7ffe8ea](https://github.com/KevinTCoughlin/lazyadb/commit/7ffe8ea1996b0d136227b2793f0bb0a0e17c3fb0))

## [0.4.8](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.7...v0.4.8) (2026-12-27)


### Fixed

* **fleet:** deduplicate device serials in Props, Shell, and Dump ([#123](https://github.com/KevinTCoughlin/lazyadb/issues/123)) ([5fa97d1](https://github.com/KevinTCoughlin/lazyadb/commit/5fa97d17451d6ad18db0d93d4e4340c9bef064c0))
* **fleet:** deduplicate target serials in Install ([#121](https://github.com/KevinTCoughlin/lazyadb/issues/121)) ([d03c0d3](https://github.com/KevinTCoughlin/lazyadb/commit/d03c0d31573c07fa642c2d461c4f9097c931203b))
* **fleet:** prefer online devices for duplicate serials in fan-outs ([#130](https://github.com/KevinTCoughlin/lazyadb/issues/130)) ([9b91681](https://github.com/KevinTCoughlin/lazyadb/commit/9b91681fe87935e6de98c91b10cffb0b70d24370))
* **groups:** list each device serial once ([#125](https://github.com/KevinTCoughlin/lazyadb/issues/125)) ([24d1b81](https://github.com/KevinTCoughlin/lazyadb/commit/24d1b812f0ae6447f6e6410d15215aa886a00a39))
* **groups:** preserve online state for duplicate device serials ([#126](https://github.com/KevinTCoughlin/lazyadb/issues/126)) ([f06b7cb](https://github.com/KevinTCoughlin/lazyadb/commit/f06b7cb7d0f543b558e1a875562987867472a8d3))
* **selection:** prefer online devices for duplicate serials ([#129](https://github.com/KevinTCoughlin/lazyadb/issues/129)) ([7883ad0](https://github.com/KevinTCoughlin/lazyadb/commit/7883ad066229cfe817f8f543a2c0e144475d5ee7))
* **ui:** keep known devices when an unrecognized mDNS service shares ID or address ([#120](https://github.com/KevinTCoughlin/lazyadb/issues/120)) ([5e3c5f9](https://github.com/KevinTCoughlin/lazyadb/commit/5e3c5f93fd0bea9c7ba2e6bb46327bd578d86d45))

## [0.4.7](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.6...v0.4.7) (2026-12-27)


### Fixed

* **cli:** reject empty -prefix filters in props ([#118](https://github.com/KevinTCoughlin/lazyadb/issues/118)) ([bbf5ff7](https://github.com/KevinTCoughlin/lazyadb/commit/bbf5ff75ee790b532ea16ad2406415ecf8a346c3))
* **cli:** reject empty device selectors ([#104](https://github.com/KevinTCoughlin/lazyadb/issues/104)) ([f790acc](https://github.com/KevinTCoughlin/lazyadb/commit/f790acc666bd34500f07c1fad72024ebce2ff3f5))
* **cli:** stop parsing flags after -- in props and groups save ([#101](https://github.com/KevinTCoughlin/lazyadb/issues/101)) ([de0d02c](https://github.com/KevinTCoughlin/lazyadb/commit/de0d02c897a3aa8677c41fa52b2409901d998e62))
* **groups:** check top-level inline groups table with TOML state ([#99](https://github.com/KevinTCoughlin/lazyadb/issues/99)) ([0eeec34](https://github.com/KevinTCoughlin/lazyadb/commit/0eeec34f575fcc1305b12187d58e8d6128026f21))
* **groups:** handle quoted TOML keys and headers in Edit and headerLine ([#102](https://github.com/KevinTCoughlin/lazyadb/issues/102)) ([43022ac](https://github.com/KevinTCoughlin/lazyadb/commit/43022acdf30e3ad95b897b663e8d54951bec594c))
* **groups:** match Unicode model names without regard to case ([#92](https://github.com/KevinTCoughlin/lazyadb/issues/92)) ([d8cd91a](https://github.com/KevinTCoughlin/lazyadb/commit/d8cd91aef38d7d69770b98e5e7dd5568f45c7082))
* **groups:** reject C1 controls in rules and sanitize group list output ([#112](https://github.com/KevinTCoughlin/lazyadb/issues/112)) ([b0340b6](https://github.com/KevinTCoughlin/lazyadb/commit/b0340b6b560bcfda56d3bc53d9cb0acd31a3dd1d))
* **logbuf:** keep different log levels out of the same stack trace ([#94](https://github.com/KevinTCoughlin/lazyadb/issues/94)) ([5f25b15](https://github.com/KevinTCoughlin/lazyadb/commit/5f25b15fcc238e8af1174143f8685282a89f78fc))
* **logcat:** keep stack traces separate across a pause ([#100](https://github.com/KevinTCoughlin/lazyadb/issues/100)) ([1e7f413](https://github.com/KevinTCoughlin/lazyadb/commit/1e7f41390d8dd7b0a9e5c50203f2919f9ef48385))
* **logcat:** preserve tag text when no PID group ends the tag ([#119](https://github.com/KevinTCoughlin/lazyadb/issues/119)) ([2752883](https://github.com/KevinTCoughlin/lazyadb/commit/2752883e6ccc56fb8d8cc2dccb5d22cd59a0bf78))
* **mcp:** reject empty device and group selectors ([#110](https://github.com/KevinTCoughlin/lazyadb/issues/110)) ([886831d](https://github.com/KevinTCoughlin/lazyadb/commit/886831d82b4c4f5d98522bc41c96731c4fe12d13))
* **mcp:** reject empty names and prefixes filters ([#115](https://github.com/KevinTCoughlin/lazyadb/issues/115)) ([f51dbdf](https://github.com/KevinTCoughlin/lazyadb/commit/f51dbdfe9b8820616cff2dd3a71a6e49df75e619))
* **test:** isolate HOME in TestLoadKnown and use POSIX printf in TestRunShellText ([#103](https://github.com/KevinTCoughlin/lazyadb/issues/103)) ([053dfcb](https://github.com/KevinTCoughlin/lazyadb/commit/053dfcb0526d5edbdad9927956a051e45e5ba027))
* **ui:** drop stale in-flight group property reads across reconnects ([#106](https://github.com/KevinTCoughlin/lazyadb/issues/106)) ([4837272](https://github.com/KevinTCoughlin/lazyadb/commit/4837272dd5ea47b51f3a63c175bb661ae625d3fa))
* **ui:** expand stack-frame tabs before truncation ([#89](https://github.com/KevinTCoughlin/lazyadb/issues/89)) ([0ddbf19](https://github.com/KevinTCoughlin/lazyadb/commit/0ddbf19696d950086cbc92c733cde2e04bf6c194))
* **ui:** expand tabs in oneLine before status bar and install truncation ([#105](https://github.com/KevinTCoughlin/lazyadb/issues/105)) ([a01dd28](https://github.com/KevinTCoughlin/lazyadb/commit/a01dd2877c71ab58b1ecbcf17765d478f98fe6ca))
* **ui:** expand tabs in pairing row text before padding and truncation ([#107](https://github.com/KevinTCoughlin/lazyadb/issues/107)) ([369963f](https://github.com/KevinTCoughlin/lazyadb/commit/369963f363e399dc2c648ee0fc2c52e4edcfba90))
* **ui:** expand tabs in tags, device labels, states, and filter header ([#114](https://github.com/KevinTCoughlin/lazyadb/issues/114)) ([beee54b](https://github.com/KevinTCoughlin/lazyadb/commit/beee54bcbdadfbf4971c3d8f4971ddb2b11d204c))
* **ui:** keep per-device save directory on overlapping screenshots ([#113](https://github.com/KevinTCoughlin/lazyadb/issues/113)) ([37419ac](https://github.com/KevinTCoughlin/lazyadb/commit/37419ac71cb0cf350ddd4b487f8c7f44447b1bd7))
* **ui:** keep the cursor visible in long log filters ([#93](https://github.com/KevinTCoughlin/lazyadb/issues/93)) ([5d2e812](https://github.com/KevinTCoughlin/lazyadb/commit/5d2e81207576974878f4ce56c915fb5fe7efa468))
* **ui:** keep the cursor visible in long prompt inputs ([#97](https://github.com/KevinTCoughlin/lazyadb/issues/97)) ([ae51cf8](https://github.com/KevinTCoughlin/lazyadb/commit/ae51cf876e94c719e3d57c631fc7cb08d2c66d34))
* **ui:** sanitize control characters in oneLine, filter header, and pairing status ([#117](https://github.com/KevinTCoughlin/lazyadb/issues/117)) ([ca01bd8](https://github.com/KevinTCoughlin/lazyadb/commit/ca01bd882f0cf67942729dc7ca8d9c3b29eff474))
* **ui:** sanitize group names in log panel header ([#109](https://github.com/KevinTCoughlin/lazyadb/issues/109)) ([3e8779a](https://github.com/KevinTCoughlin/lazyadb/commit/3e8779a7b2c7b23c6a52f95edc223ce87dfd7014))
* **ui:** sanitize screenshot directory and install APK name in status bar ([#116](https://github.com/KevinTCoughlin/lazyadb/issues/116)) ([4a28efa](https://github.com/KevinTCoughlin/lazyadb/commit/4a28efad7f04b05eecf164d8d79efd8fc002bd87))
* **ui:** show the selected screenshot’s save directory ([#111](https://github.com/KevinTCoughlin/lazyadb/issues/111)) ([ad3a226](https://github.com/KevinTCoughlin/lazyadb/commit/ad3a2266d30e68bf79e468f0edf0080f7d9a0b04))
* **ui:** use the available width for stack frames ([#91](https://github.com/KevinTCoughlin/lazyadb/issues/91)) ([0dc47c9](https://github.com/KevinTCoughlin/lazyadb/commit/0dc47c9b7281169d91c5ee7e8f10b3e562a09346))

## [0.4.6](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.5...v0.4.6) (2026-12-24)


### Fixed

* **logcat:** preserve the tag and message for PID 0 ([#85](https://github.com/KevinTCoughlin/lazyadb/issues/85)) ([156a1ea](https://github.com/KevinTCoughlin/lazyadb/commit/156a1eabb9c6f4c5ab40dc4caf592bbacfc51645))

## [0.4.5](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.4...v0.4.5) (2026-12-23)


### Fixed

* consolidate UI, ADB, fleet, groups, and collate fixes ([#71](https://github.com/KevinTCoughlin/lazyadb/issues/71)-[#81](https://github.com/KevinTCoughlin/lazyadb/issues/81)) ([#81](https://github.com/KevinTCoughlin/lazyadb/issues/81)) ([bd61a42](https://github.com/KevinTCoughlin/lazyadb/commit/bd61a424411b4dca11c0db9efe99805a91613ced))

## [0.4.4](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.3...v0.4.4) (2026-12-23)


### Fixed

* **ui:** keep Escape available in install status ([#67](https://github.com/KevinTCoughlin/lazyadb/issues/67)) ([63b5032](https://github.com/KevinTCoughlin/lazyadb/commit/63b5032e4583f0a1e79e11a7d513ffec69639cfc))
* **ui:** preserve filtered log selection when a trace starts matching ([#83](https://github.com/KevinTCoughlin/lazyadb/issues/83)) ([87eb2eb](https://github.com/KevinTCoughlin/lazyadb/commit/87eb2eb91a1de175cce8dc05ece6997b5ea59d9b))
* **ui:** remember device ID when connecting to a live mDNS row ([#70](https://github.com/KevinTCoughlin/lazyadb/issues/70)) ([c462990](https://github.com/KevinTCoughlin/lazyadb/commit/c462990e2a79f103a42f1860d69fdc4dbc84b0dd))

## [0.4.3](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.2...v0.4.3) (2026-12-21)


### Fixed

* **ui:** keep following the tail after jumping to an empty log ([#63](https://github.com/KevinTCoughlin/lazyadb/issues/63)) ([fa157a2](https://github.com/KevinTCoughlin/lazyadb/commit/fa157a293a8dcc7a59bf27f9de36faddfd7ca3b3))
* **ui:** keep group log history after a failed reload ([#61](https://github.com/KevinTCoughlin/lazyadb/issues/61)) ([28d4a40](https://github.com/KevinTCoughlin/lazyadb/commit/28d4a409cc59affe48e4a19646b3580925582ad6))

## [0.4.2](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.1...v0.4.2) (2026-12-20)


### Fixed

* **ui:** ignore mouse wheel events outside the panels ([#56](https://github.com/KevinTCoughlin/lazyadb/issues/56)) ([83832c5](https://github.com/KevinTCoughlin/lazyadb/commit/83832c5226d97e3fcd9a139f0affb86b2f4b325d))
* **ui:** keep Escape available in screenshot status ([#60](https://github.com/KevinTCoughlin/lazyadb/issues/60)) ([2422b1d](https://github.com/KevinTCoughlin/lazyadb/commit/2422b1dbfbf721e15acc9aa51a93f4bfcc05e351))

## [0.4.1](https://github.com/KevinTCoughlin/lazyadb/compare/v0.4.0...v0.4.1) (2026-12-20)


### Fixed

* **ui:** let Ctrl+C quit from text prompts ([#53](https://github.com/KevinTCoughlin/lazyadb/issues/53)) ([5a0fb18](https://github.com/KevinTCoughlin/lazyadb/commit/5a0fb188d0170130af1e01e27ab1bfcd8a737efb))

## [0.4.0](https://github.com/KevinTCoughlin/lazyadb/compare/v0.3.1...v0.4.0) (2026-12-18)


### Added

* **groups:** device groups and saved selections ([#37](https://github.com/KevinTCoughlin/lazyadb/issues/37)) ([b6ad9cc](https://github.com/KevinTCoughlin/lazyadb/commit/b6ad9cc4cdc9c9337916680d5fdb1ff6674c5902))
* **mcp:** lazyadb mcp, an MCP server for agents to drive the fleet ([#38](https://github.com/KevinTCoughlin/lazyadb/issues/38)) ([eec9c5d](https://github.com/KevinTCoughlin/lazyadb/commit/eec9c5dcc3c15f33c23c3a2e828242cdc46064ec))
* **props:** diff getprop across devices ([#35](https://github.com/KevinTCoughlin/lazyadb/issues/35)) [skip ci] ([0eca4de](https://github.com/KevinTCoughlin/lazyadb/commit/0eca4deef3ece57caae5ecbb6ed6d2afd4659031))
* **shell:** fan out a shell command with per-device reporting ([#36](https://github.com/KevinTCoughlin/lazyadb/issues/36)) ([31abdc7](https://github.com/KevinTCoughlin/lazyadb/commit/31abdc7cfa944f56c286ceddeac98ef2d1cc652c))
* **ui:** save screenshots of the scoped devices with s ([#45](https://github.com/KevinTCoughlin/lazyadb/issues/45)) ([ef85b39](https://github.com/KevinTCoughlin/lazyadb/commit/ef85b39af6ef6dd6fa3c3084645f455c725ba838))
* **ui:** scope the log and installs to a device group ([#44](https://github.com/KevinTCoughlin/lazyadb/issues/44)) ([d25635c](https://github.com/KevinTCoughlin/lazyadb/commit/d25635c9b9f08a93d584d13fc932e0d252e9a2dc))


### Fixed

* concurrent group saves, signal cleanup, and dash-led shell commands ([#39](https://github.com/KevinTCoughlin/lazyadb/issues/39)) ([5f5c7c8](https://github.com/KevinTCoughlin/lazyadb/commit/5f5c7c83064d36ce59612e45ff8bf7432179031b))
* keep a long session flat: render only the screen, reap hung adb, drop replayed lines ([#49](https://github.com/KevinTCoughlin/lazyadb/issues/49)) ([814018c](https://github.com/KevinTCoughlin/lazyadb/commit/814018c03a542e5a82732f4edcf85b5bddaeab12))
* keep concurrent known-device writes; test the adb wrappers and group selection ([#40](https://github.com/KevinTCoughlin/lazyadb/issues/40)) [skip ci] ([01253dd](https://github.com/KevinTCoughlin/lazyadb/commit/01253ddc2d6eca8955d036b8cfd7dac88780e4bc))
* parse Pixel tags holding ": ", fit the screen to narrow terminals ([#48](https://github.com/KevinTCoughlin/lazyadb/issues/48)) ([264375b](https://github.com/KevinTCoughlin/lazyadb/commit/264375bcc68900e622e030609b27c421e41be297))
* read adb's answers to connect and pair, find a screenshot behind a warning, keep traces whole per process ([#51](https://github.com/KevinTCoughlin/lazyadb/issues/51)) ([6a1d358](https://github.com/KevinTCoughlin/lazyadb/commit/6a1d358e88221e2763a3735f696ad05a8acee421))
* **ui:** fit many devices on a short screen, batch log bursts, expand a bare ~ ([#46](https://github.com/KevinTCoughlin/lazyadb/issues/46)) ([eec3b48](https://github.com/KevinTCoughlin/lazyadb/commit/eec3b484cae56a4a05ffad1ef7dfb95419f40054))
* **ui:** fit the screen to the terminal, stop stale discovery timers, clean saved device text ([#41](https://github.com/KevinTCoughlin/lazyadb/issues/41)) [skip ci] ([3704c20](https://github.com/KevinTCoughlin/lazyadb/commit/3704c20875a756e95e6b901332a0217779b464f7))
* **ui:** keep the device list when an adb devices refresh fails ([#30](https://github.com/KevinTCoughlin/lazyadb/issues/30)) [skip ci] ([2d68d13](https://github.com/KevinTCoughlin/lazyadb/commit/2d68d13f492417945bac15d5d44732458f72781e))
* **ui:** keep the log cursor on its line through filters, report failed reattaches ([#43](https://github.com/KevinTCoughlin/lazyadb/issues/43)) [skip ci] ([ac09b68](https://github.com/KevinTCoughlin/lazyadb/commit/ac09b68bd872628921e491c16286225518ad1c0b))
* **ui:** redraw a scoped log when the selection moves, stop -poll 0 spinning ([#42](https://github.com/KevinTCoughlin/lazyadb/issues/42)) [skip ci] ([9455ebf](https://github.com/KevinTCoughlin/lazyadb/commit/9455ebf8f4c6bb00fc1913c851e09bbdb07783d3))
* **ui:** refuse to start an install while one is running ([#31](https://github.com/KevinTCoughlin/lazyadb/issues/31)) [skip ci] ([f7c141d](https://github.com/KevinTCoughlin/lazyadb/commit/f7c141d539146be5d42dca1d4a90d3c7191fa957))
* **ui:** truncate by terminal cells, not runes ([#32](https://github.com/KevinTCoughlin/lazyadb/issues/32)) ([ab10aae](https://github.com/KevinTCoughlin/lazyadb/commit/ab10aae03b3be0d69e08c8027be4a5a87f9101ce))

## [0.3.1](https://github.com/KevinTCoughlin/lazyadb/compare/v0.3.0...v0.3.1) (2026-12-12)


### Fixed

* stop terminal escape sequences in device output reaching the terminal ([#27](https://github.com/KevinTCoughlin/lazyadb/issues/27)) ([0119470](https://github.com/KevinTCoughlin/lazyadb/commit/01194706de7365873dd8880551c8d3eec403c5de))

## [0.3.0](https://github.com/KevinTCoughlin/lazyadb/compare/v0.2.0...v0.3.0) (2026-12-12)


### Added

* **logcat:** filter the merged log by package name across devices ([#25](https://github.com/KevinTCoughlin/lazyadb/issues/25)) ([76bbfd0](https://github.com/KevinTCoughlin/lazyadb/commit/76bbfd02f7e326ccc43748bc38d2bd561a1fd926))

## [0.2.0](https://github.com/KevinTCoughlin/lazyadb/compare/v0.1.0...v0.2.0) (2026-12-11)


### Added

* **pairing:** pair with a QR code from the pairing panel ([#22](https://github.com/KevinTCoughlin/lazyadb/issues/22)) ([4548afd](https://github.com/KevinTCoughlin/lazyadb/commit/4548afdf2d79401b95a4f53e80c49a2cc4e21dd5))


### Fixed

* **logbuf:** keep an unindented "Caused by:" in its stack trace ([#21](https://github.com/KevinTCoughlin/lazyadb/issues/21)) [skip ci] ([94fef45](https://github.com/KevinTCoughlin/lazyadb/commit/94fef45fd983b49af3e7a04945a698eb87dcf0f0))

## 0.1.0 (2026-12-10)


### Fixed

* **adb:** read the "no permissions" device state whole ([#14](https://github.com/KevinTCoughlin/lazyadb/issues/14)) [skip ci] ([70d1b68](https://github.com/KevinTCoughlin/lazyadb/commit/70d1b686b118d2bdb58794caef0fccb25e5c132c))
* **ui:** keep the device selection on the same device when the list changes ([#13](https://github.com/KevinTCoughlin/lazyadb/issues/13)) [skip ci] ([6a4df89](https://github.com/KevinTCoughlin/lazyadb/commit/6a4df8995f83cf72337d0f1e3652df274734966f))

## Changelog

All notable changes to lazyadb are documented in this file.

This project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
Entries are generated by
[release-please](https://github.com/googleapis/release-please) from
[Conventional Commit](https://www.conventionalcommits.org/) PR titles: `feat:`
lands under **Added**, `fix:` under **Fixed**, and so on. The current
release is v0.1.0. Changes merged since the last release are collected in
the open `chore(main): release …` pull request rather than an Unreleased
section here.
