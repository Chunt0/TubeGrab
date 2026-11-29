import os

# like the service: one BLAS thread (next to busy indexing workers, more only thrash)
for v in ("OPENBLAS_NUM_THREADS", "MKL_NUM_THREADS", "OMP_NUM_THREADS"):
    os.environ.setdefault(v, "1")
