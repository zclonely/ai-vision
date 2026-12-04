from django.core.management.base import BaseCommand

from apps.core.services.collector_release import record_collector_release


class Command(BaseCommand):
    help = 'Record the verified Codex macOS ARM64 artifact offered by this deployment.'

    def handle(self, *args, **options):
        version = record_collector_release()
        self.stdout.write(f'Codex darwin/arm64: {version or "no eligible release artifact"}')
