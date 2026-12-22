#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include "libgopurr.h"

static JavaVM *gopurr_vm;
static jobject vpn_service;
static jmethodID protect_method;
static pthread_mutex_t protector_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_key_t jni_detach_key;
static int jni_detach_key_ready = 0;
static jclass string_class_ref;
static jmethodID string_ctor_bytes_charset;
static jmethodID string_get_bytes_charset;
static jstring utf8_charset_ref;

static void detach_current_thread(void *val) {
    if (gopurr_vm && val) (*gopurr_vm)->DetachCurrentThread(gopurr_vm);
}

static void clear_jni_cache(JNIEnv *env) {
    if (env) {
        if (string_class_ref) (*env)->DeleteGlobalRef(env, string_class_ref);
        if (utf8_charset_ref) (*env)->DeleteGlobalRef(env, utf8_charset_ref);
    }
    string_class_ref = NULL;
    string_ctor_bytes_charset = NULL;
    string_get_bytes_charset = NULL;
    utf8_charset_ref = NULL;
}

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *vm, void *reserved) {
    (void)reserved;
    if (!vm) return JNI_ERR;
    JNIEnv *env = NULL;
    if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) != JNI_OK || !env) {
        return JNI_ERR;
    }
    clear_jni_cache(env);

    jclass local_string_class = (*env)->FindClass(env, "java/lang/String");
    if (!local_string_class || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        if (local_string_class) (*env)->DeleteLocalRef(env, local_string_class);
        goto fail;
    }
    string_class_ref = (jclass)(*env)->NewGlobalRef(env, local_string_class);
    (*env)->DeleteLocalRef(env, local_string_class);
    if (!string_class_ref || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        goto fail;
    }

    string_ctor_bytes_charset = (*env)->GetMethodID(env, string_class_ref, "<init>", "([BLjava/lang/String;)V");
    if (!string_ctor_bytes_charset || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        goto fail;
    }

    string_get_bytes_charset = (*env)->GetMethodID(env, string_class_ref, "getBytes", "(Ljava/lang/String;)[B");
    if (!string_get_bytes_charset || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        goto fail;
    }

    jstring local_utf8 = (*env)->NewStringUTF(env, "UTF-8");
    if (!local_utf8 || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        if (local_utf8) (*env)->DeleteLocalRef(env, local_utf8);
        goto fail;
    }
    utf8_charset_ref = (jstring)(*env)->NewGlobalRef(env, local_utf8);
    (*env)->DeleteLocalRef(env, local_utf8);
    if (!utf8_charset_ref || (*env)->ExceptionCheck(env)) {
        if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
        goto fail;
    }

    gopurr_vm = vm;
    if (!jni_detach_key_ready && pthread_key_create(&jni_detach_key, detach_current_thread) == 0) {
        jni_detach_key_ready = 1;
    }
    return JNI_VERSION_1_6;

fail:
    clear_jni_cache(env);
    gopurr_vm = NULL;
    return JNI_ERR;
}

static jstring response_string(JNIEnv *env, char *response) {
    if (!response) return (*env)->NewStringUTF(env, "{\"error\":{\"code\":\"internal\",\"message\":\"The native engine returned no response\"}}");
    if (!string_class_ref || !string_ctor_bytes_charset || !utf8_charset_ref) {
        GopurrFree(response);
        return NULL;
    }
    // Go returns standard UTF-8, whereas NewStringUTF takes modified UTF-8.
    // Java's byte[] + UTF-8 constructor preserves non-ASCII and emoji names.
    size_t length = strlen(response);
    if (length > (size_t)INT32_MAX) {
        GopurrFree(response);
        return NULL;
    }
    jbyteArray bytes = (*env)->NewByteArray(env, (jsize)length);
    if (!bytes || (*env)->ExceptionCheck(env)) {
        GopurrFree(response);
        if (bytes) (*env)->DeleteLocalRef(env, bytes);
        return NULL;
    }
    (*env)->SetByteArrayRegion(env, bytes, 0, (jsize)length, (const jbyte *)response);
    GopurrFree(response);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->DeleteLocalRef(env, bytes);
        return NULL;
    }
    jstring result = (jstring)(*env)->NewObject(env, string_class_ref, string_ctor_bytes_charset, bytes, utf8_charset_ref);
    (*env)->DeleteLocalRef(env, bytes);
    if (!result || (*env)->ExceptionCheck(env)) {
        if (result) (*env)->DeleteLocalRef(env, result);
        return NULL;
    }
    return result;
}

static char *request_bytes(JNIEnv *env, jstring value) {
    if (!value || !string_get_bytes_charset || !utf8_charset_ref) return NULL;
    jbyteArray bytes = (jbyteArray)(*env)->CallObjectMethod(env, value, string_get_bytes_charset, utf8_charset_ref);
    if (!bytes || (*env)->ExceptionCheck(env)) {
        if (bytes) (*env)->DeleteLocalRef(env, bytes);
        return NULL;
    }
    jsize length = (*env)->GetArrayLength(env, bytes);
    if (length < 0 || (*env)->ExceptionCheck(env)) {
        (*env)->DeleteLocalRef(env, bytes);
        return NULL;
    }
    char *result = malloc((size_t)length + 1);
    if (result) {
        (*env)->GetByteArrayRegion(env, bytes, 0, length, (jbyte *)result);
        if ((*env)->ExceptionCheck(env)) {
            free(result);
            result = NULL;
        } else {
            result[length] = '\0';
        }
    }
    (*env)->DeleteLocalRef(env, bytes);
    return result;
}

static int protect_socket(int fd) {
    if (!gopurr_vm) return 0;
    JNIEnv *env = NULL;
    int detach_after_call = 0;
    jint state = (*gopurr_vm)->GetEnv(gopurr_vm, (void **)&env, JNI_VERSION_1_6);
    if (state == JNI_EDETACHED) {
        if (jni_detach_key_ready) {
            if ((*gopurr_vm)->AttachCurrentThreadAsDaemon(gopurr_vm, &env, NULL) != JNI_OK) return 0;
            if (pthread_setspecific(jni_detach_key, (void *)(uintptr_t)1) != 0) {
                detach_after_call = 1;
            }
        } else {
            if ((*gopurr_vm)->AttachCurrentThread(gopurr_vm, &env, NULL) != JNI_OK) return 0;
            detach_after_call = 1;
        }
    } else if (state != JNI_OK || !env) {
        return 0;
    }
    pthread_mutex_lock(&protector_lock);
    jobject service = vpn_service ? (*env)->NewLocalRef(env, vpn_service) : NULL;
    jmethodID method = protect_method;
    pthread_mutex_unlock(&protector_lock);
    int protected = 0;
    if (service && method) {
        protected = (*env)->CallBooleanMethod(env, service, method, (jint)fd) == JNI_TRUE;
        if ((*env)->ExceptionCheck(env)) { (*env)->ExceptionClear(env); protected = 0; }
    }
    if (service) (*env)->DeleteLocalRef(env, service);
    if (detach_after_call) (*gopurr_vm)->DetachCurrentThread(gopurr_vm);
    return protected;
}

static void clear_protector(JNIEnv *env) {
    pthread_mutex_lock(&protector_lock);
    if (vpn_service) (*env)->DeleteGlobalRef(env, vpn_service);
    vpn_service = NULL;
    protect_method = NULL;
    pthread_mutex_unlock(&protector_lock);
}

JNIEXPORT jstring JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeOpen(JNIEnv *env, jclass klass, jstring options) {
    (void)klass;
    char *request = request_bytes(env, options);
    if ((*env)->ExceptionCheck(env)) { free(request); return NULL; }
    char *response = GopurrOpen(request);
    free(request);
    return response_string(env, response);
}

JNIEXPORT jstring JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeCall(JNIEnv *env, jclass klass, jlong handle, jstring json) {
    (void)klass;
    char *request = request_bytes(env, json);
    if ((*env)->ExceptionCheck(env)) { free(request); return NULL; }
    char *response = GopurrCall((uint64_t)handle, request);
    free(request);
    return response_string(env, response);
}

JNIEXPORT jstring JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeStartVpn(JNIEnv *env, jclass klass, jlong handle, jint fd, jobject service, jstring plan_token) {
    (void)klass;
    clear_protector(env);
    if (!service) return NULL;
    jclass service_class = (*env)->GetObjectClass(env, service);
    if ((*env)->ExceptionCheck(env) || !service_class) return NULL;
    jmethodID method = (*env)->GetMethodID(env, service_class, "protect", "(I)Z");
    (*env)->DeleteLocalRef(env, service_class);
    if ((*env)->ExceptionCheck(env) || !method) return NULL;
    jobject global_service = (*env)->NewGlobalRef(env, service);
    if ((*env)->ExceptionCheck(env) || !global_service) return NULL;
    pthread_mutex_lock(&protector_lock);
    vpn_service = global_service;
    protect_method = method;
    pthread_mutex_unlock(&protector_lock);
    char *token = request_bytes(env, plan_token);
    if ((*env)->ExceptionCheck(env)) { free(token); clear_protector(env); return NULL; }
    char *response = GopurrStartVPNWithPlan((uint64_t)handle, fd, (void *)protect_socket, token);
    free(token);
    if (!response || strstr(response, "\"error\"") != NULL) {
        clear_protector(env);
    }
    return response_string(env, response);
}

JNIEXPORT jstring JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeStopVpn(JNIEnv *env, jclass klass, jlong handle) {
    (void)klass;
    char *response = GopurrStopVPN((uint64_t)handle);
    clear_protector(env);
    return response_string(env, response);
}

JNIEXPORT void JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeClose(JNIEnv *env, jclass klass, jlong handle) {
    (void)klass;
    GopurrClose((uint64_t)handle);
    clear_protector(env);
}

JNIEXPORT void JNICALL Java_io_github_gopurr_nativeapp_NativeEngine_nativeCancelPending(JNIEnv *env, jclass klass, jlong handle) {
    (void)env;
    (void)klass;
    GopurrCancelPending((uint64_t)handle);
}
