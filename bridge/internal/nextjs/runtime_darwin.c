//go:build darwin && cgo

#include "runtime.h"
#include <CommonCrypto/CommonDigest.h>
#include <JavaScriptCore/JavaScript.h>
#include <sqlite3.h>
#include <stdlib.h>
#include <string.h>
#include <uuid/uuid.h>

struct QueueJS {
    JSGlobalContextRef ctx;
    JSObjectRef dispatch;
    JSClassRef statement;
    sqlite3 *db;
};

#define CALLBACK(name) static JSValueRef name(JSContextRef ctx, JSObjectRef fn, JSObjectRef self, \
    size_t count, const JSValueRef args[], JSValueRef *exception)

static JSValueRef text(JSContextRef ctx, const char *s) {
    JSStringRef str = JSStringCreateWithUTF8CString(s);
    JSValueRef value = JSValueMakeString(ctx, str);
    JSStringRelease(str);
    return value;
}

static char *utf8(JSContextRef ctx, JSValueRef value, size_t *len) {
    JSStringRef str = JSValueToStringCopy(ctx, value, NULL);
    if (!str) return NULL;
    size_t cap = JSStringGetMaximumUTF8CStringSize(str);
    char *buf = malloc(cap);
    size_t size = buf ? JSStringGetUTF8CString(str, buf, cap) : 0;
    JSStringRelease(str);
    if (!size) { free(buf); return NULL; }
    if (len) *len = size - 1;
    return buf;
}

static JSValueRef get(JSContextRef ctx, JSObjectRef object, const char *name) {
    JSStringRef key = JSStringCreateWithUTF8CString(name);
    JSValueRef v = JSObjectGetProperty(ctx, object, key, NULL);
    JSStringRelease(key);
    return v;
}

static void set(JSContextRef ctx, JSObjectRef object, const char *name, JSValueRef value) {
    JSStringRef key = JSStringCreateWithUTF8CString(name);
    JSObjectSetProperty(ctx, object, key, value, kJSPropertyAttributeNone, NULL);
    JSStringRelease(key);
}

static JSValueRef fail(JSContextRef ctx, JSValueRef *exception, int rc) {
    *exception = text(ctx, sqlite3_errstr(rc));
    return JSValueMakeUndefined(ctx);
}

CALLBACK(sha256) {
    size_t n;
    char *input = count == 1 ? utf8(ctx, args[0], &n) : NULL;
    if (!input) return fail(ctx, exception, SQLITE_MISUSE);
    unsigned char hash[CC_SHA256_DIGEST_LENGTH];
    CC_SHA256(input, (CC_LONG)n, hash);
    free(input);
    char result[sizeof(hash)*2 + 1] = {0};
    const char *hex = "0123456789abcdef";
    for (size_t i = 0; i < sizeof(hash); ++i) {
        result[2*i] = hex[hash[i] >> 4];
        result[2*i+1] = hex[hash[i] & 15];
    }
    return text(ctx, result);
}

CALLBACK(new_uuid) {
    uuid_t id;
    uuid_string_t buf;
    uuid_generate_random(id);
    uuid_unparse_lower(id, buf);
    return text(ctx, buf);
}

CALLBACK(exec_sql) {
    QueueJS *q = JSObjectGetPrivate(self);
    if (!q) return fail(ctx, exception, SQLITE_MISUSE);
    char *sql = count == 1 ? utf8(ctx, args[0], NULL) : NULL;
    if (!sql) return fail(ctx, exception, SQLITE_MISUSE);
    int rc = sqlite3_exec(q->db, sql, NULL, NULL, NULL);
    free(sql);
    return rc == SQLITE_OK ? JSValueMakeUndefined(ctx) : fail(ctx, exception, rc);
}

CALLBACK(prepare) {
    QueueJS *q = JSObjectGetPrivate(self);
    if (!q) return fail(ctx, exception, SQLITE_MISUSE);
    char *sql = count == 1 ? utf8(ctx, args[0], NULL) : NULL;
    if (!sql) return fail(ctx, exception, SQLITE_MISUSE);
    sqlite3_stmt *stmt = NULL;
    int rc = sqlite3_prepare_v2(q->db, sql, -1, &stmt, NULL);
    free(sql);
    if (rc != SQLITE_OK || !stmt) return fail(ctx, exception, rc);
    return JSObjectMake(ctx, q->statement, stmt);
}

// Bind UTF-8 with its explicit length. SQLite treats leading U+FEFF in
// text16 as a byte-order marker, even when it is part of the user data.
static int bind_values(JSContextRef ctx, sqlite3_stmt *s, size_t count, const JSValueRef args[]) {
    JSObjectRef named = count == 1 && JSValueIsObject(ctx, args[0]) ? JSValueToObject(ctx, args[0], NULL) : NULL;
    int n = sqlite3_bind_parameter_count(s);
    if (!named && count != n) return SQLITE_RANGE;
    for (int i = 1; i <= n; i++) {
        const char *key = sqlite3_bind_parameter_name(s, i);
        if (named && !key) return SQLITE_RANGE;
        JSValueRef value = named ? get(ctx, named, key+1) : args[i-1];
        int rc;
        switch (JSValueGetType(ctx, value)) {
        case kJSTypeNull: rc = sqlite3_bind_null(s, i); break;
        case kJSTypeNumber: rc = sqlite3_bind_double(s, i, JSValueToNumber(ctx, value, NULL)); break;
        case kJSTypeString: {
            size_t len;
            char *str = utf8(ctx, value, &len);
            if (!str) return SQLITE_NOMEM;
            rc = sqlite3_bind_text64(s, i, str, len, free, SQLITE_UTF8);
            break;
        }
        default: return SQLITE_MISMATCH;
        }
        if (rc != SQLITE_OK) return rc;
    }
    return SQLITE_OK;
}

static JSObjectRef read_row(JSContextRef ctx, sqlite3_stmt *s) {
    JSObjectRef row = JSObjectMake(ctx, NULL, NULL);
    for (int i = 0; i < sqlite3_column_count(s); i++) {
        JSValueRef value;
        switch (sqlite3_column_type(s, i)) {
        case SQLITE_INTEGER: case SQLITE_FLOAT:
            value = JSValueMakeNumber(ctx, sqlite3_column_double(s, i));
            break;
        case SQLITE_TEXT: {
            const JSChar *chars = sqlite3_column_text16(s, i);
            JSStringRef str = JSStringCreateWithCharacters(chars, sqlite3_column_bytes16(s, i)/2);
            value = JSValueMakeString(ctx, str);
            JSStringRelease(str);
            break;
        }
        default: value = JSValueMakeNull(ctx);
        }
        set(ctx, row, sqlite3_column_name(s, i), value);
    }
    return row;
}

enum mode {RUN, GET, ALL};
static JSValueRef execute(JSContextRef ctx, JSObjectRef self, size_t count, const JSValueRef args[],
                          JSValueRef *exception, enum mode mode) {
    sqlite3_stmt *s = JSObjectGetPrivate(self);
    if (!s) return fail(ctx, exception, SQLITE_MISUSE);
    int rc = bind_values(ctx, s, count, args);
    JSValueRef result = JSValueMakeUndefined(ctx);
    JSObjectRef rows = mode == ALL ? JSObjectMakeArray(ctx, 0, NULL, NULL) : NULL;
    unsigned i = 0;
    if (rc == SQLITE_OK) {
        while ((rc = sqlite3_step(s)) == SQLITE_ROW) {
            if (mode == GET && i == 0) result = read_row(ctx, s);
            if (rows) JSObjectSetPropertyAtIndex(ctx, rows, i, read_row(ctx, s), NULL);
            ++i;
        }
    }
    sqlite3_reset(s);
    sqlite3_clear_bindings(s);
    if (rc != SQLITE_DONE) return fail(ctx, exception, rc);
    if (mode == RUN) {
        sqlite3 *db = sqlite3_db_handle(s);
        JSObjectRef info = JSObjectMake(ctx, NULL, NULL);
        set(ctx, info, "changes", JSValueMakeNumber(ctx, sqlite3_changes(db)));
        set(ctx, info, "lastInsertRowid", JSValueMakeNumber(ctx, sqlite3_last_insert_rowid(db)));
        return info;
    }
    return rows ? rows : result;
}

CALLBACK(run) { return execute(ctx, self, count, args, exception, RUN); }
CALLBACK(first) { return execute(ctx, self, count, args, exception, GET); }
CALLBACK(all) { return execute(ctx, self, count, args, exception, ALL); }

static JSClassRef class_with(JSStaticFunction *methods) {
    JSClassDefinition def = kJSClassDefinitionEmpty;
    def.staticFunctions = methods;
    return JSClassCreate(&def);
}

QueueJS *queue_open(const char *path, const char *script, char **error) {
    QueueJS *q = calloc(1, sizeof(*q));
    if (!q) { *error = strdup("allocation failed"); return NULL; }
    int rc = sqlite3_open_v2(path, &q->db, SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE, NULL);
    // Match the Node 24 native queue. macOS SQLite otherwise defaults to NORMAL
    // WAL commits, an extra F_FULLFSYNC at checkpoints and truncating
    // the reusable WAL allocation to 32 KiB after a checkpoint.
    if (rc == SQLITE_OK) rc = sqlite3_exec(q->db,
        "PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;"
        "PRAGMA fullfsync=OFF; PRAGMA checkpoint_fullfsync=OFF;"
        "PRAGMA journal_size_limit=-1;", NULL, NULL, NULL);
    if (rc == SQLITE_OK) rc = sqlite3_wal_autocheckpoint(q->db, 1000);
    if (rc == SQLITE_OK && strcmp(path, ":memory:") != 0) {
        // journal_mode can silently retain the previous mode. Never start the
        // queue on disk unless the connection actually has the expected policy.
        sqlite3_stmt *check = NULL;
        rc = sqlite3_prepare_v2(q->db,
            "SELECT 1 FROM pragma_journal_mode, pragma_synchronous, pragma_fullfsync, "
            " pragma_checkpoint_fullfsync, pragma_journal_size_limit"
            " WHERE journal_mode='wal' AND synchronous=2 AND fullfsync=0"
            " AND checkpoint_fullfsync=0 AND journal_size_limit=-1",
            -1, &check, NULL);
        if (rc == SQLITE_OK) rc = sqlite3_step(check);
        sqlite3_finalize(check);
        if (rc == SQLITE_ROW) rc = SQLITE_OK;
    }
    if (rc != SQLITE_OK) {
        *error = strdup(rc == SQLITE_DONE ? "unexpected SQLite write policy" : sqlite3_errstr(rc));
        queue_close(q);
        return NULL;
    }
    JSGlobalContextRef ctx = q->ctx = JSGlobalContextCreate(NULL);
    JSObjectRef global = JSContextGetGlobalObject(ctx);
    static JSStaticFunction db_methods[] = {{"exec", exec_sql, 0}, {"prepare", prepare, 0}, {NULL}};
    static JSStaticFunction stmt_methods[] = {{"run", run, 0}, {"get", first, 0}, {"all", all, 0}, {NULL}};
    q->statement = class_with(stmt_methods);
    JSClassRef db_class = class_with(db_methods);
    set(ctx, global, "nativeDB", JSObjectMake(ctx, db_class, q));
    JSClassRelease(db_class);
    set(ctx, global, "nativeSHA256", JSObjectMakeFunctionWithCallback(ctx, NULL, sha256));
    set(ctx, global, "nativeUUID", JSObjectMakeFunctionWithCallback(ctx, NULL, new_uuid));
    JSStringRef source = JSStringCreateWithUTF8CString(script);
    JSValueRef exception = NULL;
    JSValueRef value = JSEvaluateScript(ctx, source, NULL, NULL, 1, &exception);
    JSStringRelease(source);
    if (!exception && (!value || !JSValueIsObject(ctx, value) || !JSObjectIsFunction(ctx, JSValueToObject(ctx, value, NULL))))
        value = get(ctx, global, "nextDispatch");
    if (exception || !value || !JSValueIsObject(ctx, value) ||
        !JSObjectIsFunction(ctx, JSValueToObject(ctx, value, NULL))) {
        *error = exception ? utf8(ctx, exception, NULL) : strdup("missing nextDispatch");
        queue_close(q);
        return NULL;
    }
    q->dispatch = JSValueToObject(ctx, value, NULL);
    JSValueProtect(ctx, q->dispatch);
    return q;
}

char *queue_call(QueueJS *q, const char *request) {
    JSContextRef ctx = q->ctx;
    JSValueRef arg = text(ctx, request), exception = NULL;
    JSValueRef value = JSObjectCallAsFunction(ctx, q->dispatch, NULL, 1, &arg, &exception);
    if (exception || !value || !JSValueIsString(ctx, value)) {
        if (!sqlite3_get_autocommit(q->db)) sqlite3_exec(q->db, "ROLLBACK", NULL, NULL, NULL);
        return NULL;
    }
    return utf8(ctx, value, NULL);
}

void queue_close(QueueJS *q) {
    if (q->dispatch) JSValueUnprotect(q->ctx, q->dispatch);
    if (q->ctx) JSGlobalContextRelease(q->ctx);
    if (q->statement) JSClassRelease(q->statement);
    // The trusted queue prepares a fixed set of statements at initialization.
    if (q->db) {
        sqlite3_stmt *stmt;
        while ((stmt = sqlite3_next_stmt(q->db, NULL))) sqlite3_finalize(stmt);
        sqlite3_close(q->db);
    }
    free(q);
}
