import hashlib
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from django.core.management import call_command
from django.db import OperationalError
from django.db.models.query import QuerySet
from django.test import TestCase, override_settings
from django.urls import reverse

from apps.core.models import CollectorReleaseState


class CollectorReleaseTests(TestCase):
    def setUp(self):
        self.root = Path(self.enterContext(TemporaryDirectory()))
        self.enterContext(override_settings(AIVISION_PLUGIN_ARTIFACTS_DIR=str(self.root)))
        self.policy = dict(platform='darwin', arch='arm64', level='required',
                           reason='Fixture: repair Privacy mode.', affected_versions=['1.2.9'],
                           collection_modes=['privacy'])

    def publish(self, version, *, policy=None, content=None, system='darwin', arch='arm64'):
        filename = f'cdxhooks-{version}-{system}-{arch}'
        directory = self.root / 'codex' / version
        directory.mkdir(parents=True, exist_ok=True)
        content = content if content is not None else version.encode()
        path = directory / filename
        path.write_bytes(content)
        item = dict(filename=filename, label='Fixture', platform=system, arch=arch,
                    target_filename='cdxhooks', sha256=hashlib.sha256(content).hexdigest(),
                    collection_modes=['full', 'privacy'])
        index = dict(version=version, downloads=[item])
        if policy is not None:
            index['update_policy'] = policy
        (directory.parent / 'latest.json').write_text(json.dumps(index))
        return path

    def catalog(self):
        response = self.client.get(reverse('onboarding_catalog'))
        self.assertEqual(response.status_code, 200)
        return next(entry for entry in response.json()['data']['agents'] if entry['key'] == 'codex')

    def test_read_only_catalog_tracks_only_verified_deployment_transitions(self):
        self.publish('1.2.9')
        self.assertNotIn('version_change', self.catalog())
        self.assertFalse(CollectorReleaseState.objects.exists())
        call_command('record_collector_release')
        self.assertNotIn('version_change', self.catalog())
        self.publish('1.2.10', policy=self.policy)
        self.assertNotIn('version_change', self.catalog())
        self.assertEqual(self.catalog()['update_policy'], self.policy)
        for _ in range(2):
            call_command('record_collector_release')
            self.assertEqual(self.catalog()['version_change'], {'previous': '1.2.9', 'current': '1.2.10'})
        self.publish('1.2.10', content=b'rebuilt same version')
        self.assertNotIn('version_change', self.catalog())
        call_command('record_collector_release')
        self.assertNotIn('version_change', self.catalog())
        self.publish('1.2.9')
        call_command('record_collector_release')
        self.assertNotIn('version_change', self.catalog())
        self.assertNotIn('update_policy', self.catalog())

    def test_policy_and_history_require_unambiguous_eligible_artifact(self):
        for version, system, arch in [('dev', 'darwin', 'arm64'), ('1.2.10-rc.1', 'darwin', 'arm64'),
                                      ('01.2.10', 'darwin', 'arm64'), ('1.2.10', 'darwin', 'x64'),
                                      ('1.2.10', 'linux-gnu', 'arm64')]:
            with self.subTest(version=version, system=system, arch=arch):
                self.publish('1.2.9')
                call_command('record_collector_release')
                self.publish(version, policy=self.policy, system=system, arch=arch)
                call_command('record_collector_release')
                entry = self.catalog()
                self.assertNotIn('version_change', entry)
                self.assertNotIn('update_policy', entry)
                self.publish('1.2.11')
                call_command('record_collector_release')
                self.assertNotIn('version_change', self.catalog())

    def test_missing_and_corrupt_artifacts_break_the_history(self):
        for remove in (False, True):
            with self.subTest(remove=remove):
                self.publish('1.2.9')
                call_command('record_collector_release')
                path = self.publish('1.2.10')
                if remove:
                    path.unlink()
                else:
                    path.write_bytes(b'does not match manifest')
                call_command('record_collector_release')
                self.assertFalse(CollectorReleaseState.objects.exists())
                self.publish('1.2.11')
                call_command('record_collector_release')
                self.assertNotIn('version_change', self.catalog())

    def test_malformed_policy_preserves_installable_artifact(self):
        for invalid in ({'level': 'mandatory'}, {'reason': ''}, {'reason': ['not text']},
                        {'arch': 'x64'}, {'affected_versions': ['1.2.11']}, {'affected_versions': []},
                        {'affected_versions': ['1.2.9-rc.1']}, {'collection_modes': ['other']},
                        {'private': 'unexpected'}):
            with self.subTest(fields=list(invalid)):
                self.publish('1.2.10', policy={**self.policy, **invalid})
                entry = self.catalog()
                self.assertEqual((entry['version'], len(entry['downloads'])), ('1.2.10', 1))
                self.assertNotIn('update_policy', entry)

    def test_unavailable_database_preserves_file_backed_catalog(self):
        self.publish('1.2.10', policy=self.policy)
        with patch.object(QuerySet, 'first', side_effect=OperationalError('fixture unavailable')):
            entry = self.catalog()
        self.assertEqual(entry['version'], '1.2.10')
        self.assertNotIn('version_change', entry)

    def test_concurrent_start_retries_against_the_version_that_actually_won(self):
        self.publish('1.2.8')
        call_command('record_collector_release')
        self.publish('1.2.10')
        update = QuerySet.update
        def interleave(query, **fields):
            # Another starter commits between the read and conditional write.
            update(CollectorReleaseState.objects.filter(current_version='1.2.8'),
                   current_version='1.2.9', current_sha256='9' * 64, previous_version='1.2.8')
            return update(query, **fields)
        with patch.object(QuerySet, 'update', interleave):
            call_command('record_collector_release')
        self.assertEqual(self.catalog()['version_change'], {'previous': '1.2.9', 'current': '1.2.10'})
