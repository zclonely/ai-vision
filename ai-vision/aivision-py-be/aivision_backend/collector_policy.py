"""Release-manifest contract shared by the Codex artifact builder and public API."""
import re


def stable_version(value):
    if not isinstance(value, str) or len(value) > 64:
        return None
    component = r'(?:0|[1-9][0-9]*)'
    if not re.fullmatch(rf'{component}\.{component}\.{component}', value):
        return None
    return tuple(map(int, value.split('.')))


def validate_update_policy(policy, version, modes):
    """Reject ambiguous policies and policies that the offered binary cannot satisfy."""
    fields = {'platform', 'arch', 'level', 'reason', 'collection_modes', 'affected_versions'}
    if not isinstance(policy, dict) or policy.keys() != fields:
        raise ValueError('Expected the six Codex update_policy fields')
    if (policy['platform'], policy['arch']) != ('darwin', 'arm64'):
        raise ValueError('Only the darwin/arm64 Codex collector supports update policies')
    if policy['level'] not in ('recommended', 'required'):
        raise ValueError('Expected a recommended or required update level')
    reason = policy['reason']
    if not isinstance(reason, str) or not reason.strip() or len(reason) > 512 or not reason.isprintable():
        raise ValueError('Expected a public, single-line update reason of up to 512 characters')
    affected = policy['affected_versions']
    current = stable_version(version)
    if (not current or not isinstance(affected, list) or not affected
            or any(not (prior := stable_version(v)) or prior >= current for v in affected)
            or len(affected) != len(set(affected))):
        raise ValueError('Expected distinct affected stable versions older than the offered collector')
    selected = policy['collection_modes']
    if (not isinstance(selected, list) or not selected
            or any(mode not in ('full', 'privacy') or mode not in modes for mode in selected)
            or len(selected) != len(set(selected))):
        raise ValueError('Expected distinct collection modes supported by the offered collector')
