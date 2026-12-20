"""Emit OPNsense API endpoints as JSON by reusing the opnsense/docs parser.

Usage:
    uv run --locked --group api-contract python tools/opnsense_api_contract/extract.py \
      --docs <opnsense/docs checkout> --source <tree to scan> [--min N] [--strict]

Output (stdout): JSON array of
    {"repository", "plugin", "controller_path", "module", "controller",
     "command", "methods": [...], "parameters": [{"name", "required"}], "path": "api/<m>/<c>/<command>"}

Parameters are null for unknown signatures and [] for declared zero arguments.
The controller path is relative to the repository. Plugin names include their
category (e.g. dns/ddclient) and are empty for core controllers.

Fault isolation: each controller is parsed individually. A controller the vendored
phply grammar cannot parse (e.g. a third-party plugin using PHP syntax outside the
grammar's support, such as a class-constant array dereference) is skipped with a
warning to stderr naming the file, and extraction continues with the rest — so one bad
file degrades to "N of M parsed" instead of crashing the whole run and emitting no JSON.
The --min endpoint-count floor still guards against catastrophic breakage. Pass --strict
to restore fail-fast behaviour. A failure parsing a firmware or Kea lease controller
always aborts so a broken parser cannot be reported as a removed action.
"""

import argparse
import contextlib
import json
import os
import re
import sys
from pathlib import Path

FIRMWARE = "Core/Api/FirmwareController.php"
LEASES = "Kea/Api/LeasesController.php"
LEASE_CHILDREN = {"Kea/Api/Leases4Controller.php", "Kea/Api/Leases6Controller.php"}
CONTRACT_CONTROLLERS = {FIRMWARE, LEASES, *LEASE_CHILDREN}


def _iter_controller_files(source, exclude):
    """Yield the API controller files under source, mirroring the upstream
    lib.utils.collect_api_modules walk/filters (controller.php under a
    mvc/app/controllers tree, in an .../Api dir). Include firmware for the
    specific actions the exporter calls, even though the docs skip it."""
    for root, _dirs, files in os.walk(source):
        for fname in sorted(files):
            filename = os.path.join(root, fname)
            if any(filename.endswith(x) for x in exclude if x != FIRMWARE):
                continue
            if (
                filename.lower().endswith("controller.php")
                and filename.find("mvc/app/controllers") > -1
                and root.endswith("Api")
            ):
                yield filename


def _provenance(source, file):
    """Record repository-relative controller paths for combined and standalone checkouts."""
    relative = file.relative_to(source)
    if relative.parts[0] in {"core", "plugins"}:
        relative = Path(*relative.parts[1:])
    # Core starts at src/, plugins at category/name/src/.
    plugin, sep, _ = relative.as_posix().partition("/src/opnsense/mvc/")
    if not sep:
        plugin = ""
    return {
        "repository": "plugins" if plugin else "core",
        "plugin": plugin,
        "controller_path": relative.as_posix(),
    }


def _declarations(source, scanner):
    """Keep declarations for strict parsing, omitting method implementations.

    The docs grammar recovers from modern expressions such as exponentiation
    and arrow functions. Its lexer still provides balanced block boundaries.
    """
    scanner.input(source)
    depth = 0
    start = 0
    parts = []
    while token := scanner.next_lexer_token():
        if token.type == "COMMENT" and token.value.startswith("#["):
            # This lexer treats attributes and the rest of their line as a
            # comment. Never mistake a hidden declaration for a deletion.
            raise ValueError("PHP attributes unsupported by the docs lexer")
        if token.type in {"LBRACE", "CURLY_OPEN", "DOLLAR_OPEN_CURLY_BRACES"}:
            depth += 1
            if depth == 2:
                # The grammar predates PHP return types. Firmware uses : array.
                header = source[start : token.lexpos]
                parts.append(re.sub(r"\)\s*:\s*array\s*$", ")", header) + "{")
        elif token.type == "RBRACE":
            if depth == 2:
                start = token.lexpos
            depth -= 1
    if depth:
        raise ValueError("unbalanced controller braces")
    parts.append(source[start:])
    return "".join(parts)


def _class_name(name, namespace, imports):
    """Resolve a class reference against the PHP namespace and use aliases."""
    if not name or name.startswith("\\"):
        return (name or "").lstrip("\\").casefold()
    first, sep, rest = name.partition("\\")
    prefix = imports.get(first.casefold())
    if first.casefold() == "namespace" and sep:
        name = rest
    elif prefix:
        return (prefix + sep + rest).casefold()
    return f"{namespace}\\{name}".lstrip("\\").casefold()


def _reject_recovery(token):
    where = f"line {token.lineno}" if token else "end of file"
    raise ValueError(f"unsupported controller declaration at {where}")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--docs", required=True, help="path to an opnsense/docs checkout")
    ap.add_argument("--source", required=True, help="path to a tree containing *Controller.php")
    ap.add_argument("--min", type=int, default=0, help="fail if fewer than N endpoints are found")
    ap.add_argument(
        "--strict",
        action="store_true",
        help="abort on the first unparseable controller instead of skip-and-warn",
    )
    args = ap.parse_args()

    sys.path.insert(0, args.docs)
    try:
        # The caller supplies this checkout at runtime with --docs.
        from lib import ApiParser, lexer, make_parser  # ty: ignore[import-not-found]
        from lib.phply import phpast  # ty: ignore[import-not-found]
        from lib.utils import EXCLUDE_CONTROLLERS  # ty: ignore[import-not-found]
    except Exception as exc:  # noqa: BLE001 - report runtime parser import failures and exit 2
        print(f"failed to import opnsense docs parser from {args.docs}: {exc}", file=sys.stderr)
        return 2

    class PublicApiParser(ApiParser):
        def _parse_method(self, node):
            # The docs parser drops visibility when it builds an Action. Filter
            # here so implicit public methods and inherited defaults still work.
            if "private" in node.modifiers or "protected" in node.modifiers:
                return
            super()._parse_method(node)

        def parse_headers(self):
            # Keep the class identity and declarations. The docs parser normally
            # discards both and adds default actions based on the parent name.
            self.parser = make_parser()
            self.parser.errorfunc = _reject_recovery
            headers = _declarations(self._data, lexer.clone())
            roots = self.parser.parse(headers, lexer=lexer.clone(), tracking=True)
            classes = [node for node in roots if isinstance(node, phpast.Class)]
            if len(classes) != 1 or classes[0].name != Path(self.base_filename).stem:
                raise ValueError("expected one matching controller class")
            return classes[0], roots

        def parse_contract_class(self):
            cls, roots = self.parse_headers()
            self.headers = cls
            self.is_abstract = cls.type == "abstract"
            # A same-named parent imported from another namespace is not
            # evidence of inheritance from the neighbouring Kea controller.
            namespaces = [n.name for n in roots if isinstance(n, phpast.Namespace)]
            if len(namespaces) > 1:
                raise ValueError("multiple controller namespaces")
            namespace = namespaces[0] if namespaces else ""
            imports = {
                (item.alias or item.name.split("\\")[-1]).casefold(): item.name.lstrip("\\")
                for node in roots
                if isinstance(node, phpast.UseDeclarations)
                for item in node.nodes
            }
            self.class_name = _class_name(cls.name, namespace, {})
            self.base_class = _class_name(cls.extends, namespace, imports)

            # Recoveries inside bodies may inform verb hints only when the
            # complete method inventory agrees with the strict parse.
            self.parser.errorfunc = self._p_error
            full = self.parser.parse(self._data, lexer=lexer.clone(), tracking=True)
            (body,) = [node for node in full if isinstance(node, phpast.Class)]

            def signatures(controller):
                return [
                    (n.name, n.modifiers) for n in controller.nodes if isinstance(n, phpast.Method)
                ]

            if body.name != cls.name or signatures(body) != signatures(cls):
                raise ValueError("incomplete controller parse")
            self.declarations = {
                node.name: node for node in body.nodes if isinstance(node, phpast.Method)
            }
            for node in self.declarations.values():
                if "abstract" not in node.modifiers:
                    self._parse_method(node)

    def independent_methods(parser):
        # A helper return type or an import can be outside the grammar even
        # when the action is simple. Split the body-free source at class
        # member boundaries, keeping modifiers and the entire parameter list.
        source = _declarations(parser._data, lexer.clone())
        scanner = lexer.clone()
        scanner.input(source)
        depth = 0
        start = 0
        classes = []
        in_controller = False
        methods = []
        strict = make_parser()
        strict.errorfunc = _reject_recovery
        while token := scanner.token():
            if depth == 0 and token.type == "CLASS":
                classes.append(scanner.token().value)
                in_controller = classes[-1] == Path(parser.base_filename).stem
            elif token.type == "LBRACE":
                depth += 1
                if depth == 1:
                    start = token.lexpos + 1
            elif token.type == "SEMI" and depth == 1:
                start = token.lexpos + 1
            elif token.type == "RBRACE":
                depth -= 1
                if depth == 0:
                    in_controller = False
                if depth != 1 or not in_controller:
                    continue
                member = source[start : token.lexpos + 1]
                start = token.lexpos + 1
                if "Action" not in member:
                    continue
                try:
                    (cls,) = strict.parse(
                        "<?php class Controller {" + member + "}",
                        lexer=lexer.clone(),
                        tracking=True,
                    )
                except ValueError:
                    continue
                if len(cls.nodes) == 1:
                    methods.append(cls.nodes[0])
        return methods if classes == [Path(parser.base_filename).stem] else []

    def parameters(parser):
        # The docs Action joins defaults with commas, which can also occur
        # inside a default. Use the declarations before that conversion.
        # Never infer zero arguments from a synthetic base-class action or
        # trust a recovered parse that may have discarded parameter tokens.
        if hasattr(parser, "headers"):
            methods = parser.headers.nodes
        else:
            try:
                methods = independent_methods(parser)
            except Exception:  # noqa: BLE001 - unsupported headers leave the route visible
                return {}
        return {
            re.sub(r"([A-Z])", r"_\1", method.name[:-6]).lower(): [
                {"name": p.name, "required": p.default is None} for p in method.params
            ]
            for method in methods
            if isinstance(method, phpast.Method)
            and method.name.endswith("Action")
            and not {"abstract", "private", "protected"}.intersection(method.modifiers)
        }

    def optional_probe(method):
        # Firmware status uses a positive POST branch to refresh the data,
        # then returns the status outside it. The docs heuristic sees POST
        # alone. Leave the verb unknown for that shape, but retain warnings
        # for a POST guard that rejects other requests.
        return any(
            isinstance(stmt, phpast.If)
            and isinstance(stmt.expr, phpast.MethodCall)
            and stmt.expr.name == "isPost"
            and not stmt.else_
            and not stmt.elseifs
            for stmt in method.nodes[:-1]
        ) and isinstance(method.nodes[-1], phpast.Return)

    controllers = []
    signatures = {}
    special = {}
    bad = []
    for filename in _iter_controller_files(args.source, EXCLUDE_CONTROLLERS):
        file = Path(filename)
        key = "/".join(file.parts[-3:])
        try:
            # The upstream parser prints diagnostics ("error in filename ...") to stdout
            # before raising; redirect that to stderr so our JSON output stays clean.
            with contextlib.redirect_stdout(sys.stderr):
                parser = PublicApiParser(filename, False)
                if key in CONTRACT_CONTROLLERS:
                    parser.parse_contract_class()
                    special[file] = parser
                else:
                    controllers.append((file, parser.parse_api_php()))
                signatures[file] = parameters(parser)
        except Exception as exc:  # noqa: BLE001 - isolate parser failures per controller
            if args.strict or key in CONTRACT_CONTROLLERS:
                print(f"failed to parse {filename}: {exc}", file=sys.stderr)
                return 1
            print(f"warning: skipping unparseable controller {filename}: {exc}", file=sys.stderr)
            bad.append(filename)

    if bad:
        print(
            f"parsed {len(controllers) + len(special)} controllers, skipped {len(bad)} unparseable",
            file=sys.stderr,
        )

    out = []

    def emit(file, module, controller, action, methods, declared_in=None):
        out.append(
            {
                **_provenance(args.source, file),
                "module": module,
                "controller": controller,
                "command": action.command,
                "methods": list(methods),
                "parameters": signatures[declared_in or file].get(action.command),
                "path": f"api/{module}/{controller}/{action.command}",
            }
        )

    for file, parser in special.items():
        if parser.is_abstract or file.name == "LeasesController.php":
            continue
        actions = parser.api_commands
        if file.name == "FirmwareController.php":
            for name in ("info", "status"):
                if action := actions.get(name):
                    methods = action.methods
                    if (
                        name == "status"
                        and methods == ["POST"]
                        and optional_probe(parser.declarations["statusAction"])
                    ):
                        methods = []
                    emit(file, parser.module_name, parser.controller, action, methods)
            continue

        # Resolve only the direct Kea inheritance within this source directory.
        # Even a non-public declaration shadows the inherited search.
        for action in actions.values():
            emit(file, parser.module_name, parser.controller, action, action.methods)
        if "searchAction" in parser.declarations:
            continue
        base = special.get(file.with_name("LeasesController.php"))
        if not base or not base.is_abstract or base.class_name != parser.base_class:
            continue
        if action := base.api_commands.get("search"):
            emit(
                file,
                parser.module_name,
                parser.controller,
                action,
                action.methods,
                file.with_name("LeasesController.php"),
            )

    for file, controller in controllers:
        # Abstract controllers (e.g. filter_base, Kea's Leases base) are non-instantiable
        # PHP base classes, never registered as routable MVC controllers — paths built
        # from them 404 live. Skip them so the manifest holds only real endpoints (#146).
        if getattr(controller, "is_abstract", False):
            continue
        for action in controller.actions:
            emit(file, controller.module, controller.controller, action, action.methods)

    if len(out) < args.min:
        print(
            f"only {len(out)} endpoints found, expected >= {args.min}; parser likely broke",
            file=sys.stderr,
        )
        return 3

    json.dump(out, sys.stdout)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
