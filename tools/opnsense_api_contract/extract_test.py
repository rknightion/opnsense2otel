import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = os.path.dirname(os.path.abspath(__file__))


def _docs_repo():
    path = os.environ.get("OPNSENSE_DOCS_REPO")
    if not path:
        raise RuntimeError("set OPNSENSE_DOCS_REPO to a checkout of github.com/opnsense/docs")
    return path


def _controller_dir(root, module):
    d = os.path.join(
        root, "src", "opnsense", "mvc", "app", "controllers", "OPNsense", module, "Api"
    )
    os.makedirs(d)
    return d


def _place_valid(root):
    dest = _controller_dir(root, "Sample")
    shutil.copy(
        os.path.join(HERE, "testdata", "Sample", "Api", "ExampleController.php"),
        os.path.join(dest, "ExampleController.php"),
    )


def _place_bad(root):
    dest = _controller_dir(root, "Bad")
    shutil.copy(
        os.path.join(HERE, "testdata", "Bad", "Api", "InstallerController.php"),
        os.path.join(dest, "InstallerController.php"),
    )


def _run_extract(source, *extra, check=True):
    p = subprocess.run(
        [
            sys.executable,
            os.path.join(HERE, "extract.py"),
            "--docs",
            _docs_repo(),
            "--source",
            source,
            *extra,
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    if check:
        assert p.returncode == 0, f"rc={p.returncode} stderr={p.stderr}"
    return p


def test_extract_emits_endpoints():
    # The upstream walker requires the controller to live under a path containing
    # 'mvc/app/controllers' and ending in '/Api'. Build that layout from the fixture.
    with tempfile.TemporaryDirectory() as tmp:
        _place_valid(tmp)
        p = _run_extract(tmp)
        endpoints = json.loads(p.stdout)
        by_path = {e["path"]: e for e in endpoints}

        assert "api/sample/example/search" in by_path, by_path
        assert "api/sample/example/status" in by_path, by_path
        # search action detects POST from isPost(); status defaults to GET.
        assert "POST" in by_path["api/sample/example/search"]["methods"]
        assert by_path["api/sample/example/status"]["methods"] == ["GET"]


def test_abstract_controller_emits_no_endpoints():
    # #146: an abstract base controller is non-routable, so extract.py must emit zero
    # entries for it, while a concrete sibling's actions are still emitted.
    with tempfile.TemporaryDirectory() as tmp:
        _place_valid(tmp)  # concrete OPNsense/Sample/Api/ExampleController.php
        absdir = _controller_dir(tmp, "Abstract")
        shutil.copy(
            os.path.join(HERE, "testdata", "Abstract", "Api", "BaseController.php"),
            os.path.join(absdir, "BaseController.php"),
        )

        p = _run_extract(tmp)
        by_path = {e["path"]: e for e in json.loads(p.stdout)}

        # Concrete sibling still emitted.
        assert "api/sample/example/search" in by_path, by_path
        # Abstract controller emits nothing.
        abstract = [path for path in by_path if path.startswith("api/abstract/")]
        assert abstract == [], f"abstract controller should emit no endpoints, got {abstract}"


def test_one_unparseable_controller_is_skipped_not_fatal():
    # #111: a valid controller alongside one the phply grammar cannot parse (PHP enum,
    # standing in for the Zenarmor construct) must exit 0, emit the valid controller's
    # endpoints, and warn naming the bad file — not crash the whole run.
    with tempfile.TemporaryDirectory() as tmp:
        _place_valid(tmp)
        _place_bad(tmp)
        p = _run_extract(tmp)
        by_path = {e["path"]: e for e in json.loads(p.stdout)}
        assert "api/sample/example/search" in by_path, by_path
        assert "InstallerController.php" in p.stderr, p.stderr
        assert "skipping unparseable" in p.stderr, p.stderr


def test_all_unparseable_below_min_exits_nonzero():
    # The --min floor still guards catastrophic breakage: only the bad controller is
    # present (0 endpoints), so --min 1 must fail even though skip-and-warn tolerated it.
    with tempfile.TemporaryDirectory() as tmp:
        _place_bad(tmp)
        p = _run_extract(tmp, "--min", "1", check=False)
        assert p.returncode != 0, p.stdout
        assert "skipping unparseable" in p.stderr, p.stderr


def test_strict_mode_fails_fast_on_unparseable():
    # --strict restores fail-fast: an unparseable controller aborts with a non-zero exit.
    with tempfile.TemporaryDirectory() as tmp:
        _place_valid(tmp)
        _place_bad(tmp)
        p = _run_extract(tmp, "--strict", check=False)
        assert p.returncode == 1, f"rc={p.returncode} stderr={p.stderr}"
        assert "failed to parse" in p.stderr, p.stderr


def test_mixed_visibility_keeps_public_and_inherited_actions(tmp_path):
    dest = _controller_dir(tmp_path, "Sample")
    controller = os.path.join(dest, "SettingsController.php")
    with open(controller, "w") as f:
        f.write("""<?php
class SettingsController extends ApiMutableModelControllerBase
{
    public function statusAction() {}
    function implicitAction() {}
    private function remoteServiceAction() {}
    final protected function helperAction() {}
}
""")
    endpoints = json.loads(_run_extract(tmp_path, "--strict").stdout)
    assert sorted(e["command"] for e in endpoints) == ["get", "implicit", "set", "status"]


def test_contract_reports_newly_private_action_missing(tmp_path):
    dest = _controller_dir(tmp_path, "Core")
    controller = os.path.join(dest, "ServiceController.php")
    refs = []
    for visibility in ("public", "private"):
        with open(controller, "w") as f:
            f.write(f"""<?php
class ServiceController extends ApiControllerBase
{{
    {visibility} function searchAction() {{}}
    public function statusAction() {{}}
}}
""")
        manifest = tmp_path / f"{visibility}.json"
        manifest.write_text(_run_extract(tmp_path, "--strict", "--min", "1").stdout)
        refs.extend(["--ref", f"{visibility}={manifest}"])

    result = subprocess.run(
        ["go", "run", "./cmd/apicontract", *refs],
        cwd=os.path.join(HERE, "..", ".."),
        env={**os.environ, "GITHUB_OUTPUT": ""},
        capture_output=True,
        text=True,
        check=False,
    )
    # Both small manifests lack unrelated endpoints. Only the second should
    # report the exporter's service search as missing.
    assert result.returncode == 1, result.stderr
    public, private = result.stdout.split("### `private`")
    assert "### `public`" in public
    missing = "`api/core/service/search` | no matching controller/command"
    assert missing not in public
    assert missing in private


def test_firmware_and_inherited_lease_contract(tmp_path):
    core = _controller_dir(tmp_path, "Core")
    kea = _controller_dir(tmp_path, "Kea")
    firmware = Path(core, "FirmwareController.php")
    base = Path(kea, "LeasesController.php")
    leases4 = Path(kea, "Leases4Controller.php")
    leases6 = Path(kea, "Leases6Controller.php")
    firmware.write_text(r"""<?php
namespace OPNsense\Core\Api;
class FirmwareController extends ApiMutableModelControllerBase {
    public function statusAction() { if ($this->request->isPost()) { probe(); } return []; }
    public function infoAction() {}
    public function upgradeAction() {}
}
""")
    base.write_text(r"""<?php
namespace OPNsense\Kea\Api;
abstract class LeasesController extends ApiControllerBase {
    public function searchAction($scope = null) {}
}
""")
    for child in (leases4, leases6):
        child.write_text(
            r"<?php namespace OPNsense\Kea\Api; "
            + f"class {child.stem} extends LeasesController {{}}"
        )

    status = "api/core/firmware/status"
    info = "api/core/firmware/info"
    v4 = "api/kea/leases4/search"
    v6 = "api/kea/leases6/search"
    expected = {status, info, v4, v6}
    refs = []
    cases = [
        ("intact", firmware, "", "", set()),
        ("deleted", firmware, "infoAction", "removedAction", {info}),
        ("hidden", firmware, "public function status", "private function status", {status}),
        ("reparented", leases4, "extends LeasesController", "extends OtherController", {v4}),
        ("removed", base, "searchAction", "lookupAction", {v4, v6}),
        ("protected", base, "public function", "protected function", {v4, v6}),
        ("override", leases6, "{}", "{ private function searchAction() {} }", {v6}),
    ]
    for name, source, old, new, missing in cases:
        original = source.read_text()
        source.write_text(original.replace(old, new))
        result = _run_extract(tmp_path)
        source.write_text(original)
        rows = json.loads(result.stdout)
        if name == "intact":
            signatures = {row["path"]: row["parameters"] for row in rows}
            assert signatures[v4] == signatures[v6] == [{"name": "$scope", "required": False}]
            assert signatures[status] == signatures[info] == []
        routes = [row["path"] for row in rows]
        assert sorted(routes) == sorted(expected - missing), name
        manifest = tmp_path / f"{name}.json"
        manifest.write_text(result.stdout)
        refs.extend(["--ref", f"{name}={manifest}"])

    # Every tiny manifest lacks unrelated paths. Check the precise missing rows
    # per ref, including the absence of a spurious POST-only status warning.
    result = subprocess.run(
        ["go", "run", "./cmd/apicontract", *refs],
        cwd=os.path.join(HERE, "..", ".."),
        env={**os.environ, "GITHUB_OUTPUT": ""},
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 1, result.stderr
    for name, _, _, _, missing in cases:
        report = result.stdout.split(f"### `{name}`")[1].split("### ")[0]
        for route in expected:
            assert (f"`{route}`" in report) == (route in missing), (name, route)
            if route in missing:
                assert f"`{route}` | no matching controller/command" in report


def test_contract_parser_failure_aborts_before_diff(tmp_path):
    _place_valid(tmp_path)
    for module, stem in (("Core", "Firmware"), ("Kea", "Leases")):
        controller = Path(_controller_dir(tmp_path, module), f"{stem}Controller.php")
        shutil.copy(
            os.path.join(HERE, "testdata", "Bad", "Api", "InstallerController.php"), controller
        )
        result = _run_extract(tmp_path, check=False)
        assert result.returncode == 1
        assert "failed to parse" in result.stderr and controller.name in result.stderr
        assert not result.stdout
        controller.unlink()


def test_firmware_post_guard_and_unrelated_lease_parent(tmp_path):
    core = _controller_dir(tmp_path, "Core")
    kea = _controller_dir(tmp_path, "Kea")
    Path(core, "FirmwareController.php").write_text("""<?php
class FirmwareController {
    function statusAction() {
        if (!$this->request->isPost()) { return []; }
        return status();
    }
}
""")
    Path(kea, "LeasesController.php").write_text(r"""<?php
namespace OPNsense\Kea\Api;
abstract class LeasesController { public function searchAction() {} }
""")
    Path(kea, "Leases4Controller.php").write_text(r"""<?php
namespace OPNsense\Kea\Api;
use Other\LeasesController;
class Leases4Controller extends LeasesController {}
""")
    rows = json.loads(_run_extract(tmp_path).stdout)
    assert [(row["path"], row["methods"]) for row in rows] == [
        ("api/core/firmware/status", ["POST"])
    ]


def test_partial_contract_parse_is_not_a_deletion(tmp_path):
    firmware = Path(_controller_dir(tmp_path, "Core"), "FirmwareController.php")
    for declaration in (
        "private ! function infoAction() {}",
        "#[Example] public function infoAction() {}",
    ):
        firmware.write_text(f"""<?php
class FirmwareController {{
    {declaration}
    public function statusAction() {{}}
}}
""")
        result = _run_extract(tmp_path, check=False)
        assert result.returncode == 1, declaration
        assert "failed to parse" in result.stderr and firmware.name in result.stderr
        assert not result.stdout


def test_lease_inheritance_uses_resolved_class(tmp_path):
    kea = _controller_dir(tmp_path, "Kea")
    Path(kea, "LeasesController.php").write_text(r"""<?php
namespace OPNsense\Kea\Api;
abstract class LeasesController {
    public function searchAction() { $key = fn($value) => $value; }
}
""")
    child = Path(kea, "Leases4Controller.php")
    route = ["api/kea/leases4/search"]
    for imports, parent, expected in (
        ("use LeasesController;", "LeasesController", []),
        ("", r"\OPNsense\Kea\Api\LeasesController", route),
        (r"use OPNsense\Kea\Api\LeasesController as Base;", "Base", route),
    ):
        child.write_text(rf"""<?php
namespace OPNsense\Kea\Api;
{imports}
class Leases4Controller extends {parent} {{}}
""")
        rows = json.loads(_run_extract(tmp_path).stdout)
        assert [row["path"] for row in rows] == expected, parent


def test_shared_controller_provenance(tmp_path):
    _place_valid(tmp_path / "core")
    for plugin in ("ddclient", "dyndns"):
        _place_valid(tmp_path / "plugins" / "dns" / plugin)
    rows = json.loads(_run_extract(tmp_path).stdout)
    controller = "src/opnsense/mvc/app/controllers/OPNsense/Sample/Api/ExampleController.php"
    assert sorted(
        (row["repository"], row["plugin"], row["controller_path"])
        for row in rows
        if row["path"] == "api/sample/example/status"
    ) == [
        ("core", "", controller),
        ("plugins", "dns/ddclient", f"dns/ddclient/{controller}"),
        ("plugins", "dns/dyndns", f"dns/dyndns/{controller}"),
    ]


def test_positional_parameters(tmp_path):
    dest = _controller_dir(tmp_path, "Sample")
    Path(dest, "SettingsController.php").write_text("""<?php
class SettingsController extends ApiMutableModelControllerBase
{
    public function searchItemAction($id, $empty = '', $limit = -1, $value = null,
                                     $flag = false, $zero = 0, $text = 'a,b=c') {}
    public function statusAction() {}
}
""")
    rows = json.loads(_run_extract(tmp_path, "--strict").stdout)
    params = {row["command"]: row["parameters"] for row in rows}
    assert params["status"] == []
    assert params["get"] is None
    assert params["search_item"] == [
        {"name": "$id", "required": True},
        {"name": "$empty", "required": False},
        {"name": "$limit", "required": False},
        {"name": "$value", "required": False},
        {"name": "$flag", "required": False},
        {"name": "$zero", "required": False},
        {"name": "$text", "required": False},
    ]


def test_positional_recovered_signature_is_unknown(tmp_path):
    dest = _controller_dir(tmp_path, "Sample")
    Path(dest, "ExampleController.php").write_text("""<?php
class ExampleController extends ApiControllerBase {
    public function statusAction(...$args) {}
}
""")
    # The pinned grammar skips the ellipsis in a tolerant parse.
    rows = json.loads(_run_extract(tmp_path, "--strict").stdout)
    assert [(row["command"], row["parameters"]) for row in rows] == [("status", None)]


def test_positional_independent_declarations(tmp_path):
    dns = Path(_controller_dir(tmp_path, "Dnsmasq"), "SettingsController.php")
    dns.write_text("""<?php
class SettingsController extends ApiMutableModelControllerBase {
    private function buildFilterFunction(): ?callable {}
    public function searchRangeAction() {}
    public function otherAction(...$args) {}
}
""")
    interfaces = Path(_controller_dir(tmp_path, "Interfaces"), "OverviewController.php")
    interfaces.write_text(r"""<?php
use OPNsense\Interface\Autoconf;
class OverviewController extends ApiControllerBase {
    public function interfacesInfoAction($details = false) {}
}
""")
    refs = []
    for label, scope in (("original", ""), ("changed", "$scope")):
        dns.write_text(
            dns.read_text().replace("searchRangeAction()", f"searchRangeAction({scope})")
        )
        result = _run_extract(tmp_path, "--strict")
        params = {row["command"]: row["parameters"] for row in json.loads(result.stdout)}
        assert params["search_range"] == ([{"name": "$scope", "required": True}] if scope else [])
        assert params["interfaces_info"] == [{"name": "$details", "required": False}]
        assert params["other"] is None
        assert params["set"] is None
        manifest = tmp_path / f"{label}.json"
        manifest.write_text(result.stdout)
        refs.extend(["--ref", f"{label}={manifest}"])

    report = subprocess.run(
        ["go", "run", "./cmd/apicontract", *refs],
        cwd=os.path.join(HERE, "..", ".."),
        env={**os.environ, "GITHUB_OUTPUT": ""},
        capture_output=True,
        text=True,
        check=False,
    )
    # The tiny manifests omit unrelated routes. Only the changed ref should
    # flag the otherwise identical Dnsmasq action.
    assert report.returncode == 1, report.stderr
    original, changed = report.stdout.split("### `changed`")
    assert "dnsmasqRanges" not in original
    assert any("dnsmasqRanges" in line and "$scope" in line for line in changed.splitlines())


def test_positional_ignores_neighbouring_trait(tmp_path):
    service = Path(_controller_dir(tmp_path, "Dnsmasq"), "ServiceController.php")
    trait = "trait OtherService { public function statusAction($tag) {} }"
    controller = "class ServiceController extends ApiMutableServiceControllerBase {}"
    for declarations in ((trait, controller), (controller, trait)):
        service.write_text("<?php\n" + "\n".join(declarations))
        rows = json.loads(_run_extract(tmp_path, "--strict").stdout)
        params = {row["command"]: row["parameters"] for row in rows}
        assert params["status"] is None
