import logging
import os

import firebase_admin
import requests
from dotenv import load_dotenv
from firebase_admin import auth as firebase_auth
from firebase_functions import identity_fn, https_fn
from firebase_functions.options import set_global_options


# Load .env when running locally; no-op in Cloud Functions (file won't exist).
load_dotenv()

set_global_options(max_instances=1)

_app = firebase_admin.initialize_app()

logger = logging.getLogger(__name__)


def _get_admin_id_token() -> str:
    """
    Mint a short-lived Firebase ID token for the GCF service account user.

    Prerequisites (one-time setup):
      1. Create a dedicated Firebase user for this function (e.g. gcf-service@your-project.iam.gserviceaccount.com).
      2. Set the admin custom claim on that user:
           firebase_admin.auth.set_custom_user_claims(uid, {"admin": True})
      3. Set GCF_SERVICE_UID to that user's Firebase UID.
      4. The service account running this function needs the
         "Firebase Authentication Admin" IAM role to create custom tokens.
    """
    service_uid = os.environ["PERSEUS_GCF_SERVICE_UID"]
    web_api_key = os.environ["PERSUS_FIREBASE_API_KEY"]

    custom_token = firebase_auth.create_custom_token(service_uid, app=_app)
    if isinstance(custom_token, bytes):
        custom_token = custom_token.decode("utf-8")

    emulator_host = os.environ["GOOGLE_IDENTITY_TOOLKIT_API"]
    resp = requests.post(
        f"{emulator_host}/v1/accounts:signInWithCustomToken?key={web_api_key}",
        json={"token": custom_token, "returnSecureToken": True},
        timeout=10,
    )
    resp.raise_for_status()
    return resp.json()["idToken"]


@identity_fn.before_user_created()
def create_user_in_postgres(
    event: identity_fn.AuthBlockingEvent,
) -> identity_fn.BeforeCreateResponse | None:
    user = event.data
    api_url = os.environ["PERSEUS_API_URL"].rstrip("/")

    try:
        id_token = _get_admin_id_token()
        response = requests.post(
            f"{api_url}/api/v1/users",
            json={"firebase_auth_id": user.uid},
            headers={"Authorization": f"Bearer {id_token}"},
            timeout=5,
        )

        # 409 means the user row already exists — treat as success (idempotent).
        if response.status_code == 409:
            logger.info("user already exists in postgres, skipping uid=%s", user.uid)
            return identity_fn.BeforeCreateResponse()

        response.raise_for_status()
        logger.info("created postgres user for uid=%s", user.uid)
    except Exception as e:
        logger.error("failed to sync user to postgres uid=%s error=%s", user.uid, e)
        raise https_fn.HttpsError(
            code=https_fn.FunctionsErrorCode.INTERNAL,
            message="Database synchronization failed.",
        )

    return identity_fn.BeforeCreateResponse()
