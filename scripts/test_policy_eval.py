"""Self-tests for the offline evaluator in policy_eval.py."""
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import policy_eval  # noqa: E402

R = "arn:aws:iam::123456789012:role/r"


def doc(condition, effect="Allow", action="iam:TagRole", resource="*"):
    return [{"Version": "2012-10-17", "Statement": [
        {"Effect": effect, "Action": action, "Resource": resource, "Condition": condition}]}]


def allowed(condition, context, **kw):
    return policy_eval.decide(doc(condition, **kw), "iam:TagRole", R, context) == "allowed"


class Evaluator(unittest.TestCase):
    def test_if_exists_matches_absent_key(self):
        for op, value in (("StringEqualsIfExists", "a"), ("StringNotEqualsIfExists", "a"), ("StringLikeIfExists", "a*"),
                          ("StringNotLikeIfExists", "a*"), ("StringEqualsIgnoreCaseIfExists", "a"),
                          ("BoolIfExists", "true"), ("ForAnyValue:StringEqualsIfExists", "a")):
            with self.subTest(op):
                self.assertTrue(allowed({op: {"k:x": value}}, {}))
        self.assertFalse(allowed({"StringEqualsIfExists": {"k:x": "a"}}, {"k:x": "b"}))
        self.assertTrue(allowed({"StringNotEqualsIfExists": {"k:x": "a"}}, {"k:x": "b"}))
        self.assertFalse(allowed({"BoolIfExists": {"k:x": "true"}}, {"k:x": "false"}))

    def test_negated_set_operators_differ_from_every_policy_value(self):
        keys = ["a", "b"]
        any_not = {"ForAnyValue:StringNotEquals": {"aws:TagKeys": keys}}
        self.assertFalse(allowed(any_not, {"aws:TagKeys": ["a", "b"]}))
        self.assertTrue(allowed(any_not, {"aws:TagKeys": ["a", "c"]}))
        self.assertFalse(allowed(any_not, {}))
        all_not = {"ForAllValues:StringNotEquals": {"aws:TagKeys": keys}}
        self.assertFalse(allowed(all_not, {"aws:TagKeys": ["a", "c"]}))
        self.assertTrue(allowed(all_not, {"aws:TagKeys": ["c", "d"]}))
        self.assertTrue(allowed(all_not, {}))
        self.assertFalse(allowed({"StringNotEquals": {"k:x": keys}}, {"k:x": "b"}))
        self.assertTrue(allowed({"StringNotEquals": {"k:x": keys}}, {"k:x": "c"}))
        self.assertTrue(allowed({"StringNotEquals": {"k:x": keys}}, {}))

    def test_variables(self):
        same = {"StringEquals": {"aws:RequestTag/t": "${aws:ResourceTag/t}"}}
        self.assertTrue(allowed(same, {"aws:RequestTag/t": "v", "aws:ResourceTag/t": "v"}))
        self.assertFalse(allowed(same, {"aws:RequestTag/t": "v"}))
        differ = {"StringNotEquals": {"aws:RequestTag/t": "${aws:ResourceTag/t}"}}
        self.assertTrue(allowed(differ, {"aws:RequestTag/t": "v"}))
        for value in ("${*}", "${?}", "${$}", "${aws:ResourceTag/t, 'x'}"):
            with self.subTest(value), self.assertRaises(ValueError):
                allowed({"StringEquals": {"aws:RequestTag/t": value}}, {"aws:RequestTag/t": "v"})

    def test_unsupported_operators_raise(self):
        for op in ("ArnLike", "NumericLessThan", "DateGreaterThan", "IpAddress", "NullIfExists",
                   "ForAnyValue:Bool", "Sometimes:StringEquals", "BinaryEquals"):
            with self.subTest(op), self.assertRaises(ValueError):
                allowed({op: {"k:x": "1"}}, {"k:x": "1"})

    def test_patterns_and_context_keys(self):
        # fnmatchcase would treat [..] as a character class; IAM treats it literally.
        with self.assertRaises(ValueError):
            policy_eval.decide(doc({}, resource="arn:aws:iam::123456789012:role/[ab]"), "iam:TagRole", R, {})
        with self.assertRaises(ValueError):
            policy_eval.decide(doc({}, resource="arn:aws:iam::123456789012:role/${aws:username}"), "iam:TagRole", R, {})
        self.assertTrue(allowed({}, {}, resource="arn:aws:iam::123456789012:role/?"))
        self.assertEqual(policy_eval.decide(doc({}, action="IAM:tag*"), "iam:TagRole", R, {}), "allowed")
        with self.assertRaises(ValueError):
            policy_eval.decide(doc({}), "iam:TagRole", R, {"aws:TagKeys": ["a"], "AWS:TagKeys": ["b"]})
        self.assertTrue(allowed({"StringEquals": {"AWS:RequestTag/T": "v"}}, {"aws:requesttag/t": "v"}))

    def test_deny_overrides_allow(self):
        docs = doc({}) + doc({}, effect="Deny")
        self.assertEqual(policy_eval.decide(docs, "iam:TagRole", R, {}), "explicitDeny")
        self.assertEqual(policy_eval.decide(doc({}), "iam:CreateRole", R, {}), "implicitDeny")


if __name__ == "__main__":
    unittest.main()
