"""Persist the collector actually offered at deployment startup. Catalog reads never write."""
import hashlib

from django.db import DatabaseError

from aivision_backend.collector_policy import stable_version
from apps.core.models import CollectorReleaseState

from .plugin_artifacts import artifact_path, codex_pilot_download, latest_plugin, plugin_catalog


TARGET = 'codex/darwin/arm64'


def _verified_artifact():
    plugin = next((entry for entry in plugin_catalog() if entry['key'] == 'codex'), None)
    entry = latest_plugin(plugin, '') if plugin else {}
    download = codex_pilot_download(entry)
    if download:
        filename = download['url'].rsplit('/', 1)[1]
        path = artifact_path('codex', entry['version'], filename)
        if path:
            with path.open('rb') as artifact:
                if hashlib.file_digest(artifact, 'sha256').hexdigest() == download['sha256']:
                    return entry['version'], download['sha256']
    return None


def record_collector_release():
    try:
        identity = _verified_artifact()
    except (OSError, KeyError, TypeError, ValueError):
        identity = None
    if identity:
        _record(*identity)
        return identity[0]
    # A release with no eligible artifact breaks the history of comparable deployments.
    CollectorReleaseState.objects.filter(pk=TARGET).delete()
    return None


def _record(version, digest):
    # A unique target and conditional writes serialize concurrent starts without
    # depending on row locks for an absent first row.
    while True:
        state, created = CollectorReleaseState.objects.get_or_create(
            pk=TARGET, defaults={'current_version': version, 'current_sha256': digest})
        if created or (state.current_version, state.current_sha256) == (version, digest):
            return
        previous = stable_version(state.current_version)
        advances = previous is not None and previous < stable_version(version)
        changed = CollectorReleaseState.objects.filter(
            pk=TARGET, current_version=state.current_version, current_sha256=state.current_sha256
        ).update(current_version=version, current_sha256=digest,
                 previous_version=state.current_version if advances else '')
        if changed:
            return


def add_version_change(entry):
    download = codex_pilot_download(entry)
    if not download:
        return
    try:
        previous = CollectorReleaseState.objects.filter(
            pk=TARGET, current_version=entry['version'], current_sha256=download['sha256']
        ).values_list('previous_version', flat=True).first()
    except DatabaseError:
        # Installation has always been file-backed. History can be unavailable
        # during migration or a temporary database outage.
        return
    if previous:
        entry['version_change'] = {'previous': previous, 'current': entry['version']}
