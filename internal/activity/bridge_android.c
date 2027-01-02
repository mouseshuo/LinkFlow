//go:build android && cgo

#include <jni.h>
#include <stdint.h>
#include <stdatomic.h>

static _Atomic(JavaVM *) vm;
static jclass service;
static jmethodID read_activity;

// Resolve through the app class loader. A Go worker thread attached later
// cannot use FindClass to resolve application classes. Keep only the class,
// never a foreground Service instance.
JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *jvm, void *unused) {
    JNIEnv *env;
    if ((*jvm)->GetEnv(jvm, (void **)&env, JNI_VERSION_1_6) != JNI_OK)
        return JNI_VERSION_1_6;
    jclass cls = (*env)->FindClass(env, "io/github/mouseshuo/linkflow/CoreService");
    if (cls) {
        read_activity = (*env)->GetStaticMethodID(env, cls, "readActivity", "()[J");
        if (read_activity) service = (*env)->NewGlobalRef(env, cls);
        (*env)->DeleteLocalRef(env, cls);
    }
    // Optional activity support must not prevent the core from loading.
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    if (service) atomic_store(&vm, jvm);
    return JNI_VERSION_1_6;
}

int linkflow_activity(int64_t *values) {
    JavaVM *jvm = atomic_load(&vm);
    if (!jvm) return 0;
    JNIEnv *env;
    jint status = (*jvm)->GetEnv(jvm, (void **)&env, JNI_VERSION_1_6);
    if (status == JNI_EDETACHED) {
        if ((*jvm)->AttachCurrentThread(jvm, &env, NULL) != JNI_OK) return 0;
    } else if (status != JNI_OK) {
        return 0;
    }
    int ok = 0;
    jlongArray data = (jlongArray)(*env)->CallStaticObjectMethod(env, service, read_activity);
    if (!(*env)->ExceptionCheck(env) && data && (*env)->GetArrayLength(env, data) == 3) {
        (*env)->GetLongArrayRegion(env, data, 0, 3, values);
        ok = !(*env)->ExceptionCheck(env);
    }
    if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
    if (data) (*env)->DeleteLocalRef(env, data);
    if (status == JNI_EDETACHED) (*jvm)->DetachCurrentThread(jvm);
    return ok;
}
