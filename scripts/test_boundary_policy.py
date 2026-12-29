import fnmatch, hashlib, importlib.util, json, re, subprocess, sys, tempfile, unittest
from unittest import mock
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parent
INFRA = ROOT / "infra" / "aws"
spec = importlib.util.spec_from_file_location("boundary_policy", SCRIPTS / "boundary-policy.py")
bp = importlib.util.module_from_spec(spec); spec.loader.exec_module(bp)
sys.path.insert(0, str(SCRIPTS))
import policy_eval  # noqa: E402

CFG = {"account_id": "123456789012", "region": "us-east-1", "name_prefix": "app2it", "environment": "acc",
       "platform_boundary_arn": "arn:aws:iam::123456789012:policy/app2it-acc-platform-boundary",
       "project_boundary_arn": "arn:aws:iam::123456789012:policy/app2it-acc-project-boundary",
       # infra/aws is read whole, so the coverage tests need every opt-in grant.
       "codebuild_builds": True}

BLOCK = re.compile(r'^(resource|data) "([a-z0-9_]+)" "([A-Za-z0-9_-]+)" \{', re.M)
ACTIONS = re.compile(r'\b(?:actions|Action)\s*=\s*(\[[^\]]*\]|"[^"]*")')


def tf_blocks():
    """Yield (kind, type, name, body) for each top-level block in infra/aws/*.tf, by brace matching."""
    for tf in sorted(INFRA.glob("*.tf")):
        text = tf.read_text()
        for m in BLOCK.finditer(text):
            depth, i = 0, m.end() - 1
            for i in range(m.end() - 1, len(text)):
                depth += {"{": 1, "}": -1}.get(text[i], 0)
                if depth == 0:
                    break
            yield m.group(1), m.group(2), m.group(3), text[m.end():i]


def enclosing(text, pos):
    """The innermost {...} span around pos (interpolations are balanced, so plain counting works)."""
    depth, start = 0, pos
    while start > 0:
        start -= 1
        depth += {"}": 1, "{": -1}.get(text[start], 0)
        if depth < 0:
            break
    depth, end = 0, pos
    while end < len(text):
        depth += {"{": 1, "}": -1}.get(text[end], 0)
        if depth < 0:
            break
        end += 1
    return text[start:end + 1]


def identity_bodies():
    """Bodies of the identity policies in the main stack.

    Only aws_iam_role_policy and aws_iam_policy resources, and the
    aws_iam_policy_document data sources they render, are identity policies.
    Trust, bucket and key policies (resource policies) are skipped.
    """
    blocks = list(tf_blocks())
    identity = [body for kind, typ, _, body in blocks if kind == "resource" and typ in ("aws_iam_role_policy", "aws_iam_policy")]
    rendered = {n for body in identity for n in re.findall(r"data\.aws_iam_policy_document\.([A-Za-z0-9_-]+)\.json", body)}
    identity += [body for kind, typ, name, body in blocks if kind == "data" and typ == "aws_iam_policy_document" and name in rendered]
    return identity


def identity_statements():
    """(effect, actions, raw resource expressions) for each identity-policy statement.

    Only strings inside actions/Action lists are read, so condition keys, tag keys
    and ARN fragments never count as actions.
    """
    out = []
    for body in identity_bodies():
        for m in ACTIONS.finditer(body):
            stmt = enclosing(body, m.start())
            effect = "Deny" if re.search(r'\b(?:effect|Effect)\s*=\s*"Deny"', stmt) else "Allow"
            res = re.search(r"\b(?:resources|Resource)\s*=\s*(\[(?:[^\[\]]|\[[^\]]*\])*\]|[^\n,}]+)", stmt)  # allows role[0] in a list
            raw = res.group(1).strip() if res else ""
            items = re.findall(r'"[^"]*"|[A-Za-z_][A-Za-z0-9_.\[\]]*', raw[1:-1]) if raw.startswith("[") else [raw]
            out.append((effect, re.findall(r'"([^"]+)"', m.group(1)), [i for i in items if i]))
    return out


def identity_policy_namespaces():
    return {a.split(":")[0] for _, actions, _ in identity_statements() for a in actions}


def render(expr, cfg):
    """Render a Terraform resource expression from infra/aws for this installation, or fail."""
    text = (INFRA / "project-roles.tf").read_text() + (INFRA / "main.tf").read_text()
    local = {k: v for k, v in re.findall(r'^\s*(project_role_prefix|project_role_arn)\s*=\s*"([^"]+)"', text, re.M)}
    expr = expr.strip()
    m = re.fullmatch(r"aws_iam_role\.([A-Za-z0-9_]+)(?:\[0\])?\.arn", expr)
    if m:
        body = next(b for k, t, n, b in tf_blocks() if t == "aws_iam_role" and n == m.group(1))
        name = re.search(r'^\s*name\s*=\s*"([^"]+)"', body, re.M).group(1)
        expr = f'"arn:${{local.partition}}:iam::${{local.account_id}}:role/{name}"'
    elif expr.startswith("local.") and expr[6:] in local:
        expr = f'"{local[expr[6:]]}"'
    assert expr.startswith('"') and expr.endswith('"'), f"cannot render {expr}"
    s = expr[1:-1]
    for _ in range(3):
        s = (s.replace("${local.project_role_prefix}", local["project_role_prefix"])
              .replace("${local.partition}", bp.partition(cfg)).replace("${local.account_id}", cfg["account_id"])
              .replace("${var.region}", cfg["region"]).replace("${local.name}", bp.installation(cfg)))
    assert "${" not in s, f"unrendered {s}"
    return s


def allows(doc, action, resource):
    """Whether any Allow statement covers action on resource (IAM wildcards; conditions ignored)."""
    for st in doc["Statement"]:
        if st["Effect"] != "Allow":
            continue
        acts = st["Action"] if isinstance(st["Action"], list) else [st["Action"]]
        res = st["Resource"] if isinstance(st["Resource"], list) else [st["Resource"]]
        if any(fnmatch.fnmatchcase(action, a) for a in acts) and any(fnmatch.fnmatchcase(resource, r) for r in res):
            return True
    return False


def attached_managed_policies():
    return {m for tf in INFRA.glob("*.tf") for m in re.findall(r'iam::aws:policy/(?:service-role/)?([A-Za-z0-9]+)"', tf.read_text())}


class Boundaries(unittest.TestCase):
    def allowed(self):
        doc = bp.platform(CFG)
        return {a.split(":")[0] for s in doc["Statement"] if s["Effect"] == "Allow" for a in s["Action"]}

    def test_extraction_sees_the_main_stack_grants(self):
        # Guards against the extractor silently matching nothing.
        found = identity_policy_namespaces()
        for ns in ("lambda", "iam", "ec2", "cloudfront-keyvaluestore", "secretsmanager", "logs", "s3", "kms", "cloudwatch"):
            self.assertIn(ns, found)

    def test_platform_covers_every_service_the_main_stack_grants(self):
        found = identity_policy_namespaces()
        for managed in bp.PLATFORM_MANAGED_POLICIES.values():
            found |= set(managed)
        missing = sorted(found - self.allowed() - bp.CONDITION_ONLY_NAMESPACES)
        self.assertEqual(missing, [], "platform boundary must allow every service the main stack's roles use")

    def test_platform_allows_no_unused_service(self):
        used = identity_policy_namespaces() | {s for m in bp.PLATFORM_MANAGED_POLICIES.values() for s in m}
        self.assertEqual(sorted(self.allowed() - used), [], "every allowed service must be used by a platform role")

    def test_every_attached_managed_policy_is_listed(self):
        self.assertEqual(sorted(attached_managed_policies()), sorted(bp.PLATFORM_MANAGED_POLICIES))

    def test_platform_iam_covers_every_iam_grant(self):
        doc = bp.platform(CFG)
        grants = [(a, render(r, CFG)) for effect, actions, res in identity_statements() if effect == "Allow"
                  for a in actions if a.startswith("iam:") for r in res]
        self.assertTrue(any(a == "iam:CreateRole" for a, _ in grants) and any(a == "iam:PassRole" for a, _ in grants))
        missing = [(a, r) for a, r in grants if not allows(doc, a, r)]
        self.assertEqual(missing, [], "platform boundary must allow every iam: grant of the main stack")

    def test_platform_iam_is_scoped_to_app2it_roles(self):
        doc = bp.platform(CFG)
        for st in doc["Statement"]:
            if st["Effect"] == "Allow" and any(a.startswith("iam:") or a == "*" for a in st["Action"]):
                self.assertNotEqual(st["Resource"], "*")
                self.assertNotIn("iam:*", st["Action"])
        role, user = "arn:aws:iam::123456789012:role/admin", "arn:aws:iam::123456789012:user/alice"
        for action, resource in (("iam:UpdateAssumeRolePolicy", role), ("iam:PassRole", role), ("iam:AttachRolePolicy", role),
                                 ("iam:PutRolePolicy", role), ("iam:PutRolePermissionsBoundary", role),
                                 ("iam:PutUserPolicy", user), ("iam:CreateOpenIDConnectProvider", "arn:aws:iam::123456789012:oidc-provider/x"),
                                 ("iam:UpdateAssumeRolePolicy", "arn:aws:iam::123456789012:role/app2it/app2it-acc-runtime-x"),
                                 ("iam:PassRole", "arn:aws:iam::123456789012:role/app2it/other-acc-runtime-x")):
            self.assertFalse(allows(doc, action, resource), f"{action} on {resource}")

    def test_partition_is_used_everywhere(self):
        gov = dict(CFG, partition="aws-us-gov", region="us-gov-west-1",
                   platform_boundary_arn=CFG["platform_boundary_arn"].replace("arn:aws:", "arn:aws-us-gov:"),
                   project_boundary_arn=CFG["project_boundary_arn"].replace("arn:aws:", "arn:aws-us-gov:"))
        for doc in (bp.platform(gov), bp.project(gov)):
            arns = re.findall(r'"(arn:[^:"]*):', json.dumps(doc))
            self.assertTrue(arns)
            self.assertEqual(set(arns), {"arn:aws-us-gov"})
        with self.assertRaises(ValueError):
            bp.platform(dict(CFG, partition="aws-moon"))
        with self.assertRaises(ValueError):
            bp.platform(dict(gov, partition="aws"))  # boundary ARNs in another partition

    def test_boundary_arns_must_be_in_this_account(self):
        with self.assertRaises(ValueError):
            bp.platform(dict(CFG, project_boundary_arn="arn:aws:iam::999999999999:policy/app2it-acc-project-boundary"))
        with self.assertRaises(ValueError):
            bp.platform(dict(CFG, name_prefix="app2it*"))

    def test_resource_policy_denies_are_unused(self):
        deny = next(s for s in bp.platform(CFG)["Statement"] if s.get("Sid") == "NoResourcePolicyChanges")
        self.assertEqual(deny["Resource"], "*")
        granted = [a for effect, actions, _ in identity_statements() if effect == "Allow" for a in actions]
        for d in deny["Action"]:
            self.assertFalse([g for g in granted if fnmatch.fnmatchcase(d, g)], f"{d} is granted in infra/aws")
        go = "\n".join(f.read_text() for d in ("cmd", "pkg", "internal") for f in (ROOT / d).rglob("*.go") if not f.name.endswith("_test.go"))
        for d in deny["Action"]:
            self.assertNotRegex(go, r"\b" + d.split(":")[1] + r"\b", f"{d} is called by platform code")

    def test_platform_denies_boundary_tampering(self):
        doc = bp.platform(CFG)
        deny = [s for s in doc["Statement"] if s["Effect"] == "Deny"]
        actions = {a for s in deny for a in s["Action"]}
        for a in ("iam:DeleteRolePermissionsBoundary", "iam:CreatePolicyVersion", "iam:DeletePolicy",
                  "iam:SetDefaultPolicyVersion", "iam:CreateUser", "iam:CreateAccessKey", "organizations:*",
                  "iam:CreateServiceSpecificCredential", "iam:UploadSSHPublicKey", "iam:UploadSigningCertificate",
                  "iam:UpdateAccessKey", "iam:CreateOpenIDConnectProvider", "iam:CreateSAMLProvider",
                  "iam:UpdateOpenIDConnectProviderThumbprint", "iam:UpdateSAMLProvider"):
            self.assertIn(a, actions)
        tamper = next(s for s in deny if "iam:CreatePolicyVersion" in s["Action"])
        self.assertEqual(sorted(tamper["Resource"]), sorted([CFG["platform_boundary_arn"], CFG["project_boundary_arn"]]))
        put = next(s for s in deny if "iam:PutRolePermissionsBoundary" in s["Action"])
        self.assertEqual(put["Condition"]["StringNotEquals"]["iam:PermissionsBoundary"], CFG["project_boundary_arn"])
        self.assertIn("iam:CreateRole", put["Action"])

    def test_platform_denies_nothing_the_controller_needs(self):
        # The controller (pkg/deployer/roles.go, project-roles.tf) creates, tags,
        # reads, sets the inline policy of, and deletes project roles.
        deny = {a for s in bp.platform(CFG)["Statement"] if s["Effect"] == "Deny" and "Condition" not in s for a in s["Action"]}
        for a in ("iam:CreateRole", "iam:TagRole", "iam:GetRole", "iam:PutRolePolicy", "iam:DeleteRolePolicy", "iam:DeleteRole", "iam:PassRole"):
            self.assertNotIn(a, deny)

    def test_project_role_tags_only_at_creation(self):
        # The project boundary scopes logs by ${aws:PrincipalTag/app2it:function}, so an
        # existing project role's ownership tags must never change.
        doc = [bp.platform(CFG)]
        role = "arn:aws:iam::123456789012:role/app2it/app2it-acc-runtime-p1"
        tags = {"app2it:role-prefix": "app2it-acc-runtime-", "app2it:project": "p1", "app2it:function": "p1"}
        request = {f"aws:RequestTag/{k}": v for k, v in tags.items()}
        existing = {f"aws:ResourceTag/{k}": v for k, v in tags.items()}
        boundary = {"iam:PermissionsBoundary": CFG["project_boundary_arn"]}
        cases = [
            # CreateRole with Tags, with and without the new role's tags as aws:ResourceTag.
            ("create", "iam:CreateRole", dict(request, **boundary), "allowed"),
            ("create with resource tags", "iam:CreateRole", dict(request, **existing, **boundary), "allowed"),
            ("tag at create", "iam:TagRole", request, "allowed"),
            # Also the context of re-sending the same tags to an existing role; offline
            # (and in IAM) the two are indistinguishable, so that case is not repeated.
            ("tag at create with resource tags", "iam:TagRole", dict(request, **existing), "allowed"),
            ("unrelated tag key", "iam:TagRole", dict(existing, **{"aws:RequestTag/Name": "x", "aws:TagKeys": ["Name"]}),
             "explicitDeny"),
            # Several tags in one request: project unchanged, function changed.
            ("multi-tag, function changed", "iam:TagRole",
             dict(existing, **{"aws:RequestTag/app2it:project": "p1", "aws:RequestTag/app2it:function": "p2",
                               "aws:TagKeys": ["app2it:project", "app2it:function"]}), "explicitDeny"),
            ("multi-tag, nothing changed", "iam:TagRole",
             dict(existing, **{"aws:RequestTag/app2it:project": "p1", "aws:RequestTag/app2it:function": "p1",
                               "aws:TagKeys": ["app2it:project", "app2it:function"]}), "allowed"),
            ("create with extra key", "iam:CreateRole",
             dict(request, **boundary, **{"aws:RequestTag/Name": "x", "aws:TagKeys": [*tags, "Name"]}), "explicitDeny"),
            ("untag unrelated", "iam:UntagRole", dict(existing, **{"aws:TagKeys": ["Name"]}), "implicitDeny"),
        ]
        for key in tags:
            cases.append((f"create without {key}", "iam:CreateRole",
                          {k: v for k, v in dict(request, **boundary).items() if k != f"aws:RequestTag/{key}"}, "explicitDeny"))
            cases.append((f"change {key}", "iam:TagRole", dict(existing, **{f"aws:RequestTag/{key}": "other"}), "explicitDeny"))
            cases.append((f"change {key} case", "iam:TagRole",
                          dict(existing, **{f"aws:RequestTag/{key.upper()}": "other", "aws:TagKeys": [key.upper()]}),
                          "explicitDeny"))
            # A case-variant key with the same value is still denied: only canonical keys.
            cases.append((f"same {key} value, case-variant key", "iam:TagRole",
                          dict(existing, **{f"aws:RequestTag/{key.upper()}": tags[key], "aws:TagKeys": [key.upper()]}),
                          "explicitDeny"))
            cases.append((f"remove {key}", "iam:UntagRole", dict(existing, **{"aws:TagKeys": [key.upper()]}), "explicitDeny"))
        for label, action, context, expected in cases:
            with self.subTest(label):
                self.assertEqual(policy_eval.decide(doc, action, role, context), expected)
        statements = {s["Sid"]: s for s in doc[0]["Statement"]}
        function = statements["KeepProjectRoleFunctionTag"]
        self.assertEqual(function["Action"], ["iam:TagRole"])
        self.assertEqual(function["Condition"]["StringNotEquals"],
                         {"aws:RequestTag/app2it:function": "${aws:ResourceTag/app2it:function}"})

    def test_platform_code_never_retags_roles(self):
        # roles.go sets ownership tags only in CreateRole; it never calls TagRole/UntagRole.
        go = "\n".join(f.read_text() for d in ("cmd", "pkg", "internal") for f in (ROOT / d).rglob("*.go") if not f.name.endswith("_test.go"))
        self.assertIn("Tags: tags", go)
        self.assertNotRegex(go, r"\b(?:Tag|Untag)Role\b")
        # CreateRole sends exactly the three tags the boundary requires and allows.
        roles = (ROOT / "pkg/deployer/roles.go").read_text()
        line = next(l for l in roles.splitlines() if "tags := []iamtypes.Tag{" in l)
        self.assertEqual(re.findall(r'Key: aws\.String\("([^"]+)"\)', line), list(bp.PROJECT_ROLE_TAGS))
        self.assertEqual(roles.count("Tags: tags"), 1)
        self.assertNotRegex(roles, r"Tags:\s*\[\]iamtypes")

    def test_simulator_cases_hold_offline(self):
        def fake(argv, **_):
            request = json.loads(argv[argv.index("--cli-input-json") + 1])
            context = {e["ContextKeyName"]: (e["ContextKeyValues"] if e["ContextKeyType"].endswith("List")
                                             else e["ContextKeyValues"][0]) for e in request["ContextEntries"]}
            decision = policy_eval.decide([json.loads(d) for d in request["PolicyInputList"]],
                                          request["ActionNames"][0], request["ResourceArns"][0], context)
            return subprocess.CompletedProcess(argv, 0, json.dumps({"EvaluationResults": [{"EvalDecision": decision}]}), "")
        with mock.patch.object(bp.subprocess, "run", side_effect=fake) as run:
            report = bp.simulate(CFG)
        self.assertTrue(all(c.args[0][:3] == ["aws", "iam", "simulate-custom-policy"] for c in run.call_args_list))
        self.assertTrue(all(c.args[0][c.args[0].index("--region") + 1] == "us-east-1" for c in run.call_args_list))
        cases = {r["case"] for r in report["results"]}
        for case in ("reject-case-variant-key", "reject-multi-tag-function-changed", "tag-role-same-values",
                     "reject-create-role-missing-function", "reject-create-role-extra-key", "create-role"):
            self.assertIn(case, cases)

    def test_simulate_uses_the_partition_iam_region(self):
        ok = json.dumps({"EvaluationResults": [{"EvalDecision": "allowed"}]})
        for part, region, expected in (("aws", "us-east-1", "us-east-1"), ("aws-us-gov", "us-gov-west-1", "us-gov-west-1"),
                                       ("aws-cn", "cn-north-1", "cn-north-1")):
            cfg = dict(CFG, partition=part, region=region,
                       platform_boundary_arn=CFG["platform_boundary_arn"].replace("arn:aws:", f"arn:{part}:"),
                       project_boundary_arn=CFG["project_boundary_arn"].replace("arn:aws:", f"arn:{part}:"))
            with self.subTest(part), mock.patch.object(bp.subprocess, "run",
                                                      return_value=subprocess.CompletedProcess([], 0, ok, "")) as run:
                with self.assertRaises(RuntimeError):  # every case "allowed": the first expected deny fails
                    bp.simulate(cfg)
                argv = run.call_args.args[0]
                self.assertEqual(argv[argv.index("--region") + 1], expected)

    def test_region_accepts_multi_digit_numbers(self):
        for region in ("us-east-1", "ap-southeast-10", "us-gov-west-1"):
            bp.check(dict(CFG, region=region, partition="aws-us-gov",
                          platform_boundary_arn=CFG["platform_boundary_arn"].replace("arn:aws:", "arn:aws-us-gov:"),
                          project_boundary_arn=CFG["project_boundary_arn"].replace("arn:aws:", "arn:aws-us-gov:"))
                     if region.startswith("us-gov") else dict(CFG, region=region))
        for region in ("us-east", "us-east-1a", "US-EAST-1"):
            with self.assertRaises(ValueError):
                bp.check(dict(CFG, region=region))

    def test_project_boundary_matches_main_stack(self):
        doc = bp.project(CFG)
        allow = [s for s in doc["Statement"] if s["Effect"] == "Allow"]
        self.assertEqual(len(allow), 1)
        self.assertEqual(sorted(allow[0]["Action"]), ["logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"])
        self.assertIn("arn:aws:logs:us-east-1:123456789012:log-group:/aws/lambda/web/${aws:PrincipalTag/app2it:function}:*",
                      allow[0]["Resource"])
        # Exactly the statement infra/aws/project-roles.tf renders, after Terraform interpolation.
        body = next(b for k, t, n, b in tf_blocks() if t == "aws_iam_policy" and n == "project_execution_boundary")
        subst = {"${local.partition}": bp.partition(CFG), "${var.region}": CFG["region"], "${local.account_id}": CFG["account_id"], "$${": "${"}
        def render(s):
            for k, v in subst.items():
                s = s.replace(k, v)
            return s
        resources = re.search(r"Resource = \[(.*?)\]", body, re.S).group(1)
        actions = re.search(r"Action\s*=\s*\[(.*?)\]", body, re.S).group(1)
        expected = {"Effect": "Allow", "Action": re.findall(r'"([^"]+)"', actions),
                    "Resource": [render(r) for r in re.findall(r'"([^"]+)"', resources)]}
        self.assertEqual(doc["Statement"], [expected])

    def test_cli_writes_both_hashes_and_validates_config(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "c.json"; cfg.write_text(json.dumps(CFG))
            out = Path(tmp) / "out"; out.mkdir()
            grant = {"policies": {"managed-01": {"sha256": "keep-this-grant"}}, "inputs": CFG}
            (out / "manifest.json").write_text(json.dumps(grant) + "\n")
            subprocess.run([sys.executable, str(SCRIPTS / "boundary-policy.py"), "--config", str(cfg), "--out-dir", str(out)],
                           check=True, capture_output=True)
            manifest = json.loads((out / "manifest.json").read_text())
            self.assertEqual(manifest["policies"], grant["policies"])
            for name in ("platform-boundary", "project-boundary"):
                data = (out / f"{name}.json").read_bytes()
                self.assertEqual(json.loads(data)["Version"], "2012-10-17")
                self.assertEqual(manifest["boundaries"][name]["sha256"], hashlib.sha256(data).hexdigest())
            bad = dict(CFG, platform_boundary_arn="arn:aws:iam::123456789012:policy/*")
            cfg.write_text(json.dumps(bad))
            r = subprocess.run([sys.executable, str(SCRIPTS / "boundary-policy.py"), "--config", str(cfg), "--out-dir", str(out)],
                               capture_output=True, text=True)
            self.assertNotEqual(r.returncode, 0)

    def test_cli_refuses_a_manifest_from_another_config(self):
        # Hashing boundaries into another installation's manifest would make
        # mixed output look verified, so nothing may be written.
        for key, value in (("environment", "other"), ("account_id", "999999999999"),
                           ("project_boundary_arn", "arn:aws:iam::123456789012:policy/other")):
            with self.subTest(key=key), tempfile.TemporaryDirectory() as tmp:
                cfg = Path(tmp) / "c.json"; cfg.write_text(json.dumps(CFG))
                out = Path(tmp) / "out"; out.mkdir()
                before = json.dumps({"policies": {}, "inputs": dict(CFG, **{key: value})}) + "\n"
                (out / "manifest.json").write_text(before)
                r = subprocess.run([sys.executable, str(SCRIPTS / "boundary-policy.py"), "--config", str(cfg), "--out-dir", str(out)],
                                   capture_output=True, text=True)
                self.assertNotEqual(r.returncode, 0)
                self.assertIn(key, r.stderr)
                self.assertEqual((out / "manifest.json").read_text(), before)
                self.assertFalse((out / "platform-boundary.json").exists())

    def test_cli_requires_the_grant_manifest(self):
        with tempfile.TemporaryDirectory() as tmp:
            cfg = Path(tmp) / "c.json"; cfg.write_text(json.dumps(CFG))
            out = Path(tmp) / "out"
            r = subprocess.run([sys.executable, str(SCRIPTS / "boundary-policy.py"), "--config", str(cfg), "--out-dir", str(out)],
                               capture_output=True, text=True)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("manifest.json is required", r.stderr)
            self.assertFalse((out / "platform-boundary.json").exists())
            self.assertFalse((out / "project-boundary.json").exists())


if __name__ == "__main__":
    unittest.main()
