from django.db import models


class CollectorReleaseState(models.Model):
    target = models.CharField(primary_key=True, max_length=64)
    current_version = models.CharField(max_length=64)
    current_sha256 = models.CharField(max_length=64)
    previous_version = models.CharField(max_length=64, default='')

    class Meta:
        db_table = 'aivision_collector_release_state'
