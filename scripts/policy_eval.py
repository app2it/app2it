"""A small offline IAM evaluator for tests: one identity policy set, synthetic request context.

It covers only what the generators use, and raises ValueError on anything else rather
than guess:
  * Action and Resource patterns use fnmatch.fnmatchcase (actions case-folded). IAM has
    only * and ?, so a pattern containing "[" (a character class to fnmatch) is rejected.
  * Operators: StringEquals/NotEquals/Like/NotLike (optionally IgnoreCase), Null, Bool,
    each String/Bool operator optionally ...IfExists, and the ForAnyValue/ForAllValues
    qualifiers on the String operators.
  * ...IfExists: an absent key matches
    (https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_elements_condition_operators.html#Conditions_IfExists).
  * Negated operators (StringNotEquals, StringNotLike) match a value only when it
    differs from every policy value; with ForAnyValue/ForAllValues this is applied to
    each request value.
  * ${key} policy variables in String condition values. An absent variable is null:
    StringEquals fails, StringNotEquals matches
    (https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_variables.html#policy-vars-no-value).
    ${*}, ${?}, ${$}, default values and variables in Action/Resource are rejected.
  * Context keys are case-insensitive, so two context keys that differ only in case
    are rejected.
It is not AWS's evaluator; the read-only simulator and live acceptance remain the evidence.
"""
import fnmatch
import re

_STRING = {"StringEquals", "StringNotEquals", "StringLike", "StringNotLike"}
_VARIABLE = re.compile(r"\$\{([^}]*)\}")
_KEY = re.compile(r"[A-Za-z0-9-]+:[A-Za-z0-9_.:/+=@-]+")


def _check_context(context):
    folded = [k.lower() for k in context]
    if len(folded) != len(set(folded)):
        raise ValueError("context keys differ only in case: " + ", ".join(sorted(context)))


def _lookup(context, key):
    for k, v in context.items():
        if k.lower() == key.lower():
            return v if isinstance(v, list) else [v]
    return None


def _values(policy_values, context):
    out = []
    for value in policy_values if isinstance(policy_values, list) else [policy_values]:
        missing = False

        def substitute(m):
            nonlocal missing
            if not _KEY.fullmatch(m.group(1)):
                raise ValueError(f"unsupported policy variable ${{{m.group(1)}}}")
            found = _lookup(context, m.group(1))
            if found is None:
                missing = True
                return ""
            if len(found) != 1:
                raise ValueError(f"multivalued key {m.group(1)} used as a variable")
            return str(found[0])
        value = _VARIABLE.sub(substitute, str(value))
        if not missing:
            out.append(value)
    return out


def _equal(base, actual, wanted, fold):
    if fold:
        actual, wanted = actual.lower(), wanted.lower()
    if base in ("StringEquals", "StringNotEquals"):
        return actual == wanted
    return fnmatch.fnmatchcase(actual, wanted)


def _condition(op, key, policy_values, context):
    actual = _lookup(context, key)
    qualifier, _, base = op.rpartition(":")
    if qualifier not in ("", "ForAnyValue", "ForAllValues"):
        raise ValueError(f"unsupported operator {op}")
    if_exists = base.endswith("IfExists")
    base = base.removesuffix("IfExists")
    fold = base.endswith("IgnoreCase")
    base = base.removesuffix("IgnoreCase")
    if base == "Null" and not (qualifier or if_exists or fold):
        return (actual is None) == (str(policy_values).lower() == "true")
    if base == "Bool" and not (qualifier or fold):
        if actual is None:
            return if_exists
        return str(actual[0]).lower() == str(policy_values).lower()
    if base not in _STRING:
        raise ValueError(f"unsupported operator {op}")
    if if_exists and actual is None:
        return True
    negated = "Not" in base
    wanted = _values(policy_values, context)

    def matches(value):
        hit = any(_equal(base, value, w, fold) for w in wanted)
        return not hit if negated else hit
    if qualifier == "ForAnyValue":
        return any(matches(a) for a in actual or [])
    if qualifier == "ForAllValues":
        return all(matches(a) for a in actual or [])
    if actual is None:
        return negated
    return matches(actual[0])


def _patterns(value, field):
    out = value if isinstance(value, list) else [value]
    for p in out:
        if "[" in p or "${" in p:
            raise ValueError(f"unsupported {field} pattern {p}")
    return out


def _applies(statement, action, resource, context):
    if not any(fnmatch.fnmatchcase(action.lower(), a.lower()) for a in _patterns(statement["Action"], "Action")):
        return False
    if not any(fnmatch.fnmatchcase(resource, r) for r in _patterns(statement["Resource"], "Resource")):
        return False
    return all(_condition(op, key, values, context)
               for op, block in statement.get("Condition", {}).items() for key, values in block.items())


def decide(documents, action, resource, context):
    """'explicitDeny', 'allowed' or 'implicitDeny', as the IAM simulator reports them."""
    _check_context(context)
    statements = [s for d in documents for s in d["Statement"]]
    if any(s["Effect"] == "Deny" and _applies(s, action, resource, context) for s in statements):
        return "explicitDeny"
    if any(s["Effect"] == "Allow" and _applies(s, action, resource, context) for s in statements):
        return "allowed"
    return "implicitDeny"
