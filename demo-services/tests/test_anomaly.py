import unittest

import numpy as np

from demo.anomaly import MIN_TRAINING_SAMPLES, score_latest


class IsolationForestTests(unittest.TestCase):
    def test_waits_until_minimum_training_window_exists(self):
        self.assertIsNone(score_latest([[0, 0, 0, 0, 0]] * (MIN_TRAINING_SAMPLES - 1)))

    def test_flags_a_large_latest_metric_deviation(self):
        baseline = self.normal_samples()
        baseline.append([80.0, 50.0, 5.0, 95.0, 2_000_000_000.0])

        result = score_latest(baseline)

        self.assertIsNotNone(result)
        self.assertTrue(result["is_anomaly"])
        self.assertGreater(result["anomaly_score"], 0)
        self.assertEqual(result["training_samples"], MIN_TRAINING_SAMPLES)

    def test_does_not_flag_a_normal_latest_window(self):
        result = score_latest(self.normal_samples())

        self.assertIsNotNone(result)
        self.assertFalse(result["is_anomaly"])

    @staticmethod
    def normal_samples():
        rng = np.random.default_rng(42)
        return np.column_stack((
            rng.normal(2, 0.2, MIN_TRAINING_SAMPLES),
            rng.normal(0.01, 0.005, MIN_TRAINING_SAMPLES),
            rng.normal(0.2, 0.03, MIN_TRAINING_SAMPLES),
            rng.normal(10, 2, MIN_TRAINING_SAMPLES),
            rng.normal(100_000_000, 10_000_000, MIN_TRAINING_SAMPLES),
        )).tolist()


if __name__ == "__main__":
    unittest.main()
