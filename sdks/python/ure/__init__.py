"""Universal Recovery Engine (URE) official Python SDK."""

from .agent import AgentGuard, AsyncAgentGuard, recoverable_task
from .engine import AsyncRecoveryEngine, AsyncTransaction, RecoveryEngine, Transaction
from .errors import (
    UreError,
    UreHealthCheckError,
    UreIntegrityError,
    UreLockError,
    UreNotFoundError,
    UrePolicyError,
    UreValidationError,
)
from .models import (
    AuditVerification,
    Checkpoint,
    DiffReport,
    HealthCheck,
    RecoveryPlan,
    RecoveryResult,
    RehearsalReport,
    Resource,
    TransactionRecord,
    VerificationReport,
)
from .transport import CliTransport, HttpTransport, resolve_api_token, resolve_binary_path

__version__ = "0.1.0"

__all__ = [
    "__version__",
    "RecoveryEngine",
    "AsyncRecoveryEngine",
    "Transaction",
    "AsyncTransaction",
    "AgentGuard",
    "AsyncAgentGuard",
    "recoverable_task",
    "CliTransport",
    "HttpTransport",
    "resolve_api_token",
    "resolve_binary_path",
    "HealthCheck",
    "Resource",
    "Checkpoint",
    "DiffReport",
    "VerificationReport",
    "RecoveryPlan",
    "RecoveryResult",
    "RehearsalReport",
    "AuditVerification",
    "TransactionRecord",
    "UreError",
    "UreValidationError",
    "UreNotFoundError",
    "UreIntegrityError",
    "UrePolicyError",
    "UreHealthCheckError",
    "UreLockError",
]
