typedef struct QueueJS QueueJS;
QueueJS *queue_open(const char *path, const char *script, char **error);
char *queue_call(QueueJS *q, const char *request);
void queue_close(QueueJS *q);
