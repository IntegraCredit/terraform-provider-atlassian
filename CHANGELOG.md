# Changelog

## [0.2.3](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.2.2...v0.2.3) (2026-12-16)


### Features

* add field scheme resources and data source ([6cc15b7](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/6cc15b7c6a69307fddfe7a73650f6bc69d88012a))
* add field scheme resources and data source ([5002a15](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/5002a1533de8712c8649cede155bbacb45c1010d))


### Bug Fixes

* clarify kept field behavior and save no unknowns after a failed read ([af28199](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/af28199fe6953189874ce7498346f058a694fc09))
* handle bad bulk responses and values known only at apply ([fc3650a](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/fc3650a7ca021088d692965e9ca12b6cbb29891a))

## [0.2.2](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.2.1...v0.2.2) (2026-12-15)


### Bug Fixes

* retry Jira's 409 "Failed to acquire lock" for any method ([dd0032c](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/dd0032c2f028d085d6f3d099ed28ab72dc6990c8))
* retry Jira's 409 "Failed to acquire lock" for any method ([fb8d36d](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/fb8d36da006ce66e0fcd91ac26866ffb1f7ce35d))

## [0.2.1](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.2.0...v0.2.1) (2026-12-14)


### Features

* update workflow schemes in use, with status mappings ([b456f71](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/b456f71a9b2a04c33be363fd19ff0207aadac579))
* update workflow schemes in use, with status mappings ([ddd041c](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/ddd041c9b1ed89bdd20e6a5ce688856ad0273bab))


### Bug Fixes

* accept an applied scheme update after a 409 and warn about unneeded mappings ([03ce47b](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/03ce47bb2eb2c62944a851810fb9c110b228ea50))

## [0.2.0](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.15...v0.2.0) (2026-12-14)


### ⚠ BREAKING CHANGES

* when transitions is set, a transition without screen_id loses its screen in Jira on the next update. Add screen_id to the transitions that should keep theirs.

### Features

* set transition screens on workflow transitions ([9ba3b3a](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/9ba3b3af353bac3fb35f9dee242cb111e4f61321))
* set transition screens on workflow transitions ([a7534b5](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/a7534b5b8448167ff32d82646950b41e2372c314))


### Bug Fixes

* keep transition screen rules that screen_id cannot manage ([18357a0](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/18357a030dc5f32673bb3d80dd2962d7fb4ede1e))
* refuse unmanaged screen rules and keep screen rule parameters ([cd149c4](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/cd149c49960c7e74ea6b58119a2867352c4cb884))

## [0.1.15](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.14...v0.1.15) (2026-12-14)


### Bug Fixes

* stop retrying POST and PATCH requests after a server error ([27ccae8](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/27ccae8c8b29dc61c7b32ecb489d56ab6c684172))
* stop retrying POST and PATCH requests after a server error ([ef18982](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/ef1898274bf7efc7b06386147b01efb10604bf27))

## [0.1.14](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.13...v0.1.14) (2026-12-11)


### Bug Fixes

* change a status's category in place ([08eac80](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/08eac808e2d4dd634e61bba1eccc147ff4c7c747))
* change a status's category in place ([2979343](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/297934370cc818cf551030e391e1ae332a342ca8))

## [0.1.13](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.12...v0.1.13) (2026-12-09)


### Features

* create a workflow with its transitions ([4325617](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/432561761ff301e2d075665361a5cd54be46c140))
* create a workflow with its transitions ([08ea923](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/08ea923fd63c18d06d6ef0e58aa9877c3baa0f7d))


### Bug Fixes

* validate every create and keep a created workflow in state ([ac6d2cc](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/ac6d2cc1929461f9ebd43ced4e2046c7f3030301))

## [0.1.12](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.11...v0.1.12) (2026-12-09)


### Features

* manage custom field contexts and their options ([b191da4](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/b191da41e9998225af7f87d0b1774c9d58d41cd7))
* manage custom field contexts and their options ([c38590d](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/c38590d57bccfbd8b609635af7b4a48e42bac29a))


### Bug Fixes

* batch option writes and delete cascading options first ([a19b297](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/a19b2972bfeb0c776341435bc26c7609c5e17e34))
* refuse hidden option deletes and follow Jira's context rules ([4c274d9](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/4c274d9dd28c403b85ee54ecfc4747a6b5488189))

## [0.1.11](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.10...v0.1.11) (2026-12-07)


### Features

* list a screen's tabs in the atlassian_jira_screen data source ([3c301fe](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/3c301fed88ca883fabef6362144a5d6743022f5a))
* list a screen's tabs in the atlassian_jira_screen data source ([3b27879](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/3b27879bd98ddd235cfa7c6f50db65381b6f6dde))


### Bug Fixes

* don't replace tab fields when the tab ID is unknown at plan time ([07d8a69](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/07d8a69efc8c802d22fafaa21e2b8fc94a67af6d))
* move tab fields to a new tab in one update ([5b2c75a](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/5b2c75a73517c8601218aeb3b45bc50313704824))

## [0.1.10](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.9...v0.1.10) (2026-12-02)


### Bug Fixes

* plan screen tab field moves from the order Jira lists ([9fcaf40](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/9fcaf40e039a475eea1408eb927fe1a2c7dde157))

## [0.1.9](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.8...v0.1.9) (2026-12-02)


### Bug Fixes

* don't save state when creating screen tab fields fails ([bccab2d](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/bccab2d764437c6daf2a362b973f31b83c2e8834))
* Don't save state when creating screen tab fields fails ([75cd8ba](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/75cd8ba230141bc1df13b9705038e0a4d1b527d1))

## [0.1.8](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.7...v0.1.8) (2026-11-25)


### Features

* Manage the order of a screen tab's fields ([022fea4](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/022fea43de2f104b2ee0f2f48de903ce5fcb3760))

## [0.1.7](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.6...v0.1.7) (2026-11-25)


### Features

* Update a workflow in place ([f59f03b](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/f59f03bbfc442e954344db842f946d934ad77842))
* Update a workflow in place ([e975f1a](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/e975f1a093679d2aa388e48339fb1e44c5ca9fa8))


### Bug Fixes

* bound asynchronous task polling deadline ([4f9daf9](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/4f9daf9fe19f2c8d223b74dc74b636092b20b323))
* preserve live unmanaged workflow transitions ([332f062](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/332f0625fdd7a66aeb5274fe9de8cba4923c5adb))
* reject empty workflow condition groups ([a94b10e](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/a94b10e225620037771aa4e1504128a45639545c))

## [0.1.6](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.5...v0.1.6) (2026-11-25)


### Features

* Read and import a workflow's transitions ([1ce4311](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/1ce431117976a6d3d9400827d8ad459faba6fd46))
* Read and import a workflow's transitions ([5ad445d](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/5ad445dace917c2163506059b4a6ba52fc13c948))

## [0.1.5](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.4...v0.1.5) (2026-11-23)


### Bug Fixes

* Change a project's scheme in place instead of replacing it ([22be4c9](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/22be4c94b46ac9f6c0fd9638baaac075924d5e8e))
* Change project schemes in place and fix default mapping updates ([2648d1a](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/2648d1abf867364f7d16b7a4cb617e486de710a1))
* Update an issue type screen scheme's default mapping ([a4f3448](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/a4f34486c800cc07d45b55dfd66fb9ecc60ab199))

## [0.1.4](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.3...v0.1.4) (2026-11-20)


### Bug Fixes

* Read custom field searcher_key from Jira ([b99ae07](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/b99ae0749c26959e32bd1f229008d85dafb795fe))

## [0.1.3](https://github.com/IntegraCredit/terraform-provider-atlassian/compare/v0.1.2...v0.1.3) (2026-11-20)


### Bug Fixes

* Create workflows with the bulk workflow API ([908aff6](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/908aff650011997e8d4ff59ae04866d8acc7356a))
* Create workflows with the bulk workflow API ([97a1a13](https://github.com/IntegraCredit/terraform-provider-atlassian/commit/97a1a132fa80a5f566df309318d8075b65c0dbe8))

## [0.1.2](https://github.com/lbajsarowicz/terraform-provider-atlassian/compare/v0.1.1...v0.1.2) (2026-04-04)


### Bug Fixes

* add HTTP client resilience — response timeout, context-aware sleep, retry cap, pagination limit ([a347836](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/a3478365b77ab0fe7776758b9cfc50049c96f3c3))
* check startAt mismatch before appending to avoid duplicate data ([824c70b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/824c70b81072525e20902a3cd1385963dc30d665))
* prevent cross-job sweeper interference and paginate workflow Read ([588f3c7](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/588f3c7881a348fc51d4139756953202fb802c17))
* replace GetAllPages with direct Get for single-entry endpoints ([25390ce](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/25390ce192f5bbb5aac6d44ec0170ac8a9e31ff3))
* replace GetAllPages with direct Get for single-entry endpoints ([e614c7f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/e614c7fc5710f1b87ada94ed31f7cc15d6b8223f))
* resolve integration test failures and parallelize CI ([520c4fe](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/520c4fedbef47c6be87edcf51c94ba4f0cdfffa5))
* revert to default workflow scheme on Delete instead of no-op ([c1d161f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c1d161f4e658cabcac29bdcd5c0116bc71468567))
* revert to default workflow scheme on Delete instead of no-op ([9470d90](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9470d90e2090388b82840512b446bff73947c5bf))
* use Total field to terminate pagination when isLast and maxResults checks fail ([f253859](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/f253859c12792af03d3016685d4f11e7562d227b))
* use Total field to terminate pagination when isLast and maxResults checks fail ([1f492ae](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/1f492aed7e7bab0236e7de1290d7a45a1da9b52d))

## [0.1.1](https://github.com/lbajsarowicz/terraform-provider-atlassian/compare/v0.1.0...v0.1.1) (2026-04-04)


### Features

* add atlassian_jira_custom_field resource and data source ([#7](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/7)) ([850cffd](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/850cffd46566018ea791dfaa12299fc8e437dcec))
* add atlassian_jira_group data source ([2036eb7](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/2036eb721f6f5496546f11d8a7f898ccaf911032))
* add atlassian_jira_group resource ([6713aee](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6713aee95e00db2f9ebf93644f4c859c9f95374f))
* add atlassian_jira_issue_type resource and data source ([#5](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/5)) ([0ffe139](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0ffe139fccae26b2305d826b1ae76b5072904c32))
* add atlassian_jira_issue_type_screen_scheme resource, data source, and project association ([#13](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/13)) ([d571a04](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d571a0424bcd25dafa06169ec82ce52b4da28d79))
* add atlassian_jira_permission_scheme data source ([914c4f5](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/914c4f540ed744ea5a73de03c7f2e73bab6db01e))
* add atlassian_jira_permission_scheme resource ([30164af](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/30164af8619eb46801f73e12fb8507d5edfe7acb))
* add atlassian_jira_permission_scheme_grant resource ([2640360](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/26403608fa598af38a550e2c3e973c0ec515de41))
* add atlassian_jira_project data source ([25eceb0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/25eceb0ee68cc8fc9fdff15167e99ed8da356807))
* add atlassian_jira_project resource ([b73dbe0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b73dbe099e2ec4c411fa9478e9e42362e11e750b))
* add atlassian_jira_project resource ([82441ae](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/82441ae5d59e72ea5e830a9b5b8936502ab88da3))
* add atlassian_jira_project_permission_scheme resource ([4980308](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/498030888dd055545a14be463027583bd531859d))
* add atlassian_jira_project_role and project_role_actor resources ([#6](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/6)) ([7cde300](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7cde300069cfd24d8cc804ea9d4a26c491fe5a9c))
* add atlassian_jira_screen_scheme resource and data source ([#12](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/12)) ([ffd1011](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ffd10115c2d59015e159a6a62307f5470315b9f8))
* add atlassian_jira_status resource and data source ([#10](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/10)) ([8cab793](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/8cab793f2ff252b48824edf9c1e855d7e86f3b9b))
* add atlassian_jira_workflow resource and data source (structure only) ([#9](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/9)) ([d35fb79](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d35fb794891cfde169bc4174f7ed97e205f257e4))
* add HTTP client with auth and env var fallback ([cc7bf0b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/cc7bf0bc0cd20161e429826a4a0de4d3f7d04a84))
* add ImportState to permission scheme grant resource ([7345434](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7345434d30b9d46fc3371296d3307b6c48a61e54))
* add jira issue type scheme resources ([#8](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/8)) ([e4ee1d4](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/e4ee1d4e62813fd43133f2c6bd25cb539c08ba40))
* add jira screen, workflow scheme resources ([#11](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/11)) ([b8a621a](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b8a621a07ea2032671e16ffb717a412b7044be3d))
* add pagination helpers for Jira and Confluence APIs ([9bbe30f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9bbe30f0561f1d0c806681c80570bac1b692fb1e))
* add provider skeleton with Plugin Framework ([bd8458b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/bd8458b3a066b3b382492651cbb17ad82132624f))
* add retry and rate limit handling ([e687e85](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/e687e850936933185e75299fe7707a1897656dc5))
* **confluence:** add space and space permission resources ([#23](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/23)) ([6018c70](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6018c70e30e6ffa91670fd7ab648afe57c827df2))
* MVP resources — group, project, permission scheme ([486f6f0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/486f6f0a55b4948d2c405c31cf7fe4ea89eae1e3))


### Bug Fixes

* add CheckDestroy to all acceptance tests ([b5954a8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b5954a84c99daf6fb1867cea912328bb8551d47f))
* add context propagation and HTTP client timeout ([161faf5](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/161faf5374ec4ab78c65b15726eec8c6b76b3130))
* add jitter to exponential backoff ([ff1a578](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ff1a57888fc5c2be2de6bd9e00563f913a25732d))
* add missing fields to project data source ([c33306c](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c33306cc165efd27efe1d389b62d7edbdeb5bda9))
* add required scope field to status create request ([#19](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/19)) ([1d473ff](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/1d473ff5825a5f44cb3bceeed378dba7ca283c39))
* add warning when default permission scheme not found on delete ([808e738](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/808e738226ffdce55a75a405b4cb3f6238e84be4))
* apply group test patterns to project tests ([df5f387](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/df5f38791eaffa634f925edc839358ca8b2f0632))
* **ci:** configure errcheck exclusions for common Go patterns ([615f3f6](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/615f3f617170aae7f79f7db4d53dafa7defc4a10))
* **ci:** pin golangci-lint to v2.11.4 (full semver required) ([d610953](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d6109534d5d7411bdede2c1d80c8b7af3a10bc9d))
* **ci:** remove gosimple and unused linters (merged into staticcheck in v2) ([92b2135](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/92b2135ef2b85af71599f67437aa172c3980266c))
* **ci:** use correct golangci-lint v2 config schema ([9089476](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9089476f645f396f99a023b3a7b4711ec3066424))
* **ci:** use golangci-lint v2 for Go 1.25 compatibility ([b925597](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b9255979f8da72097cd64e4bd68266e5a624221e))
* clear holder_parameter when API returns empty value ([25834e8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/25834e8adbc66f22c716a0a4862355d065540690))
* consolidate env var fallback to client only ([c9686f4](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c9686f44424de0fd01a125cc8425e8ca74cafbe9))
* custom field and issue type screen scheme API compatibility ([#22](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/22)) ([0f947f1](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0f947f18109cafb373298913e77571c3b0047e2a))
* handle different statusCategory shape in POST vs GET response ([#20](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/20)) ([809ff0b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/809ff0be5bb86f9cd04e24cde8adaff5ea601065))
* handle errcheck lint errors in HTTP client ([2fbbb6a](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/2fbbb6a115b24ba04d38540fb8a2edba2c9490eb))
* handle Jira project ID as json.Number ([#15](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/15)) ([39b0563](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/39b05630f08e0374e0d122ae9ea1f4684b1c2803))
* permission scheme grant ImportState and destroy check ([#24](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/24)) ([1c3a5cc](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/1c3a5cc04644ae662a05bb84f04c5595c9556798))
* preserve plan values in project Create (POST returns partial response) ([d45eb6f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d45eb6fed55f9d816f818d4adea2d3f8cf55e9e7))
* project key exceeds 10-char limit in integration tests ([9c95046](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9c95046358a4e2f3e822accce6d53093b6e6c2eb))
* randomize test resource names ([94364c1](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/94364c1f79eff37ab81ca95d818933aaa3c7c161))
* remove duplicate jira import in provider ([9fe07a0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9fe07a0b1a4e05a4b76a8e9842c8c4cbff72cff6))
* remove Sensitive from user attribute and init empty pagination slice ([537c030](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/537c030ff4b2dfd6af8ad08d0b74ffc743aca34d))
* remove skip-github-release and update manifest for v0.1.0 ([9986ce3](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9986ce3d7d13e7d32c75d4ba7950a54c25cba8bc))
* send integer scheme ID in project permission scheme assignment ([216af53](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/216af53cf7ca449059842901b190c3ae53e1a12b))
* simplify docs-check to run tfplugindocs directly ([c169e63](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c169e6384ba95632b9a28c174ec6370a6421db1b))
* status and workflow API compatibility issues ([#21](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/21)) ([31c0023](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/31c002362e0e6251f3f1bd640d99cf33e1f670e2))
* tolerate 404 on group delete ([6526e8b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6526e8ba5213f63a18de5756ff345a4bcb593deb))
* use atomic counter for callCount in tests ([ecd0f9d](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ecd0f9de59758cbe93476278286a3fbb0e9940fb))
* use DeleteWithStatus for project delete (tolerate 404) ([0d487f8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0d487f85f9fa6e8c413e66c6a55d7cd5e7fff7b2))
* use math.MaxInt for 32-bit cross-compilation compatibility ([d8528e0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d8528e05d79a053563b734fb56ab43768112d180))
* use PathEscape for URL path segments in permission scheme resources ([8cb2817](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/8cb281740ebb03aed747b04644229669807ff033))
* use PathEscape for URL path segments in project resource ([d42aa30](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d42aa3097cf0a9ca2470735d33fe162de33ff2da))
* use t.Setenv in missing credentials test ([347ae46](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/347ae4622e2022b7128f7b9434df3104e633158a))
* validate query parameters in mock servers ([7da8ada](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7da8ada96adcac8bc615aae58424d81219f32557))

## 0.1.0 (2026-04-04)


### Features

* add atlassian_jira_custom_field resource and data source ([#7](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/7)) ([850cffd](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/850cffd46566018ea791dfaa12299fc8e437dcec))
* add atlassian_jira_group data source ([2036eb7](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/2036eb721f6f5496546f11d8a7f898ccaf911032))
* add atlassian_jira_group resource ([6713aee](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6713aee95e00db2f9ebf93644f4c859c9f95374f))
* add atlassian_jira_issue_type resource and data source ([#5](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/5)) ([0ffe139](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0ffe139fccae26b2305d826b1ae76b5072904c32))
* add atlassian_jira_issue_type_screen_scheme resource, data source, and project association ([#13](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/13)) ([d571a04](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d571a0424bcd25dafa06169ec82ce52b4da28d79))
* add atlassian_jira_permission_scheme data source ([914c4f5](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/914c4f540ed744ea5a73de03c7f2e73bab6db01e))
* add atlassian_jira_permission_scheme resource ([30164af](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/30164af8619eb46801f73e12fb8507d5edfe7acb))
* add atlassian_jira_permission_scheme_grant resource ([2640360](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/26403608fa598af38a550e2c3e973c0ec515de41))
* add atlassian_jira_project data source ([25eceb0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/25eceb0ee68cc8fc9fdff15167e99ed8da356807))
* add atlassian_jira_project resource ([b73dbe0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b73dbe099e2ec4c411fa9478e9e42362e11e750b))
* add atlassian_jira_project resource ([82441ae](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/82441ae5d59e72ea5e830a9b5b8936502ab88da3))
* add atlassian_jira_project_permission_scheme resource ([4980308](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/498030888dd055545a14be463027583bd531859d))
* add atlassian_jira_project_role and project_role_actor resources ([#6](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/6)) ([7cde300](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7cde300069cfd24d8cc804ea9d4a26c491fe5a9c))
* add atlassian_jira_screen_scheme resource and data source ([#12](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/12)) ([ffd1011](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ffd10115c2d59015e159a6a62307f5470315b9f8))
* add atlassian_jira_status resource and data source ([#10](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/10)) ([8cab793](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/8cab793f2ff252b48824edf9c1e855d7e86f3b9b))
* add atlassian_jira_workflow resource and data source (structure only) ([#9](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/9)) ([d35fb79](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d35fb794891cfde169bc4174f7ed97e205f257e4))
* add HTTP client with auth and env var fallback ([cc7bf0b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/cc7bf0bc0cd20161e429826a4a0de4d3f7d04a84))
* add ImportState to permission scheme grant resource ([7345434](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7345434d30b9d46fc3371296d3307b6c48a61e54))
* add jira issue type scheme resources ([#8](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/8)) ([e4ee1d4](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/e4ee1d4e62813fd43133f2c6bd25cb539c08ba40))
* add jira screen, workflow scheme resources ([#11](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/11)) ([b8a621a](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b8a621a07ea2032671e16ffb717a412b7044be3d))
* add pagination helpers for Jira and Confluence APIs ([9bbe30f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9bbe30f0561f1d0c806681c80570bac1b692fb1e))
* add provider skeleton with Plugin Framework ([bd8458b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/bd8458b3a066b3b382492651cbb17ad82132624f))
* add retry and rate limit handling ([e687e85](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/e687e850936933185e75299fe7707a1897656dc5))
* **confluence:** add space and space permission resources ([#23](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/23)) ([6018c70](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6018c70e30e6ffa91670fd7ab648afe57c827df2))
* MVP resources — group, project, permission scheme ([486f6f0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/486f6f0a55b4948d2c405c31cf7fe4ea89eae1e3))


### Bug Fixes

* add CheckDestroy to all acceptance tests ([b5954a8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b5954a84c99daf6fb1867cea912328bb8551d47f))
* add context propagation and HTTP client timeout ([161faf5](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/161faf5374ec4ab78c65b15726eec8c6b76b3130))
* add jitter to exponential backoff ([ff1a578](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ff1a57888fc5c2be2de6bd9e00563f913a25732d))
* add missing fields to project data source ([c33306c](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c33306cc165efd27efe1d389b62d7edbdeb5bda9))
* add required scope field to status create request ([#19](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/19)) ([1d473ff](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/1d473ff5825a5f44cb3bceeed378dba7ca283c39))
* add warning when default permission scheme not found on delete ([808e738](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/808e738226ffdce55a75a405b4cb3f6238e84be4))
* apply group test patterns to project tests ([df5f387](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/df5f38791eaffa634f925edc839358ca8b2f0632))
* **ci:** configure errcheck exclusions for common Go patterns ([615f3f6](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/615f3f617170aae7f79f7db4d53dafa7defc4a10))
* **ci:** pin golangci-lint to v2.11.4 (full semver required) ([d610953](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d6109534d5d7411bdede2c1d80c8b7af3a10bc9d))
* **ci:** remove gosimple and unused linters (merged into staticcheck in v2) ([92b2135](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/92b2135ef2b85af71599f67437aa172c3980266c))
* **ci:** use correct golangci-lint v2 config schema ([9089476](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9089476f645f396f99a023b3a7b4711ec3066424))
* **ci:** use golangci-lint v2 for Go 1.25 compatibility ([b925597](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/b9255979f8da72097cd64e4bd68266e5a624221e))
* clear holder_parameter when API returns empty value ([25834e8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/25834e8adbc66f22c716a0a4862355d065540690))
* consolidate env var fallback to client only ([c9686f4](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c9686f44424de0fd01a125cc8425e8ca74cafbe9))
* custom field and issue type screen scheme API compatibility ([#22](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/22)) ([0f947f1](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0f947f18109cafb373298913e77571c3b0047e2a))
* handle different statusCategory shape in POST vs GET response ([#20](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/20)) ([809ff0b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/809ff0be5bb86f9cd04e24cde8adaff5ea601065))
* handle errcheck lint errors in HTTP client ([2fbbb6a](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/2fbbb6a115b24ba04d38540fb8a2edba2c9490eb))
* handle Jira project ID as json.Number ([#15](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/15)) ([39b0563](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/39b05630f08e0374e0d122ae9ea1f4684b1c2803))
* permission scheme grant ImportState and destroy check ([#24](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/24)) ([1c3a5cc](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/1c3a5cc04644ae662a05bb84f04c5595c9556798))
* preserve plan values in project Create (POST returns partial response) ([d45eb6f](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d45eb6fed55f9d816f818d4adea2d3f8cf55e9e7))
* project key exceeds 10-char limit in integration tests ([9c95046](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9c95046358a4e2f3e822accce6d53093b6e6c2eb))
* randomize test resource names ([94364c1](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/94364c1f79eff37ab81ca95d818933aaa3c7c161))
* remove duplicate jira import in provider ([9fe07a0](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/9fe07a0b1a4e05a4b76a8e9842c8c4cbff72cff6))
* remove Sensitive from user attribute and init empty pagination slice ([537c030](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/537c030ff4b2dfd6af8ad08d0b74ffc743aca34d))
* send integer scheme ID in project permission scheme assignment ([216af53](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/216af53cf7ca449059842901b190c3ae53e1a12b))
* simplify docs-check to run tfplugindocs directly ([c169e63](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/c169e6384ba95632b9a28c174ec6370a6421db1b))
* status and workflow API compatibility issues ([#21](https://github.com/lbajsarowicz/terraform-provider-atlassian/issues/21)) ([31c0023](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/31c002362e0e6251f3f1bd640d99cf33e1f670e2))
* tolerate 404 on group delete ([6526e8b](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/6526e8ba5213f63a18de5756ff345a4bcb593deb))
* use atomic counter for callCount in tests ([ecd0f9d](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/ecd0f9de59758cbe93476278286a3fbb0e9940fb))
* use DeleteWithStatus for project delete (tolerate 404) ([0d487f8](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/0d487f85f9fa6e8c413e66c6a55d7cd5e7fff7b2))
* use PathEscape for URL path segments in permission scheme resources ([8cb2817](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/8cb281740ebb03aed747b04644229669807ff033))
* use PathEscape for URL path segments in project resource ([d42aa30](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/d42aa3097cf0a9ca2470735d33fe162de33ff2da))
* use t.Setenv in missing credentials test ([347ae46](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/347ae4622e2022b7128f7b9434df3104e633158a))
* validate query parameters in mock servers ([7da8ada](https://github.com/lbajsarowicz/terraform-provider-atlassian/commit/7da8ada96adcac8bc615aae58424d81219f32557))

## Changelog
