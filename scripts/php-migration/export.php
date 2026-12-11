<?php

declare(strict_types=1);

function writeLine($file, string $line): void {
    if (fwrite($file, $line) !== strlen($line)) {
        throw new RuntimeException('Could not write the complete record.');
    }
}

function jsonLine(array $value): string {
    return json_encode($value, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES) . "\n";
}

function exportTable(PDO $db, string $directory, string $name): array {
    if (!preg_match('/\A[A-Za-z0-9_]+\z/', $name)) {
        throw new RuntimeException('Invalid source table name.');
    }
    $definition = $db->query("SHOW CREATE TABLE `$name`")->fetch(PDO::FETCH_NUM)[1];
    $columns = $db->query("SHOW FULL COLUMNS FROM `$name`")->fetchAll(PDO::FETCH_ASSOC);
    $binaryColumns = [];
    foreach ($columns as $column) {
        if (preg_match('/\A(?:binary|varbinary|bit|(?:tiny|medium|long)?blob|geometry|point|linestring|polygon|multi\w+)(?:\(|\z)/i', $column['Type'])) {
            $binaryColumns[$column['Field']] = true;
        }
    }

    $path = $directory . '/' . $name . '.jsonl';
    $file = fopen($path, 'xb');
    if ($file === false) {
        throw new RuntimeException('Cannot create source table export.');
    }
    $count = 0;
    $db->setAttribute(PDO::MYSQL_ATTR_USE_BUFFERED_QUERY, false);
    try {
        $rows = $db->query("SELECT * FROM `$name`");
        while (($row = $rows->fetch(PDO::FETCH_ASSOC)) !== false) {
            foreach ($row as $key => $value) {
                if ($value !== null && (isset($binaryColumns[$key]) || str_contains($value, "\0") || !preg_match('//u', $value))) {
                    $row[$key] = ['base64' => base64_encode($value)];
                }
            }
            writeLine($file, jsonLine($row));
            $count++;
        }
    } finally {
        fclose($file);
        $db->setAttribute(PDO::MYSQL_ATTR_USE_BUFFERED_QUERY, true);
    }
    $digest = hash_file('sha256', $path);
    if ($digest === false) {
        throw new RuntimeException('Cannot checksum source table export.');
    }
    return ['name' => $name, 'rows' => $count, 'sha256' => $digest, 'definition' => $definition];
}

try {
    if (PHP_SAPI !== 'cli' || $argc !== 2 || !is_dir($argv[1])) {
        throw new RuntimeException('Expected a private export directory.');
    }
    $socket = getenv('NEXTBUF_PHP_MYSQL_SOCKET');
    $database = getenv('NEXTBUF_PHP_MYSQL_DATABASE');
    $user = getenv('NEXTBUF_PHP_MYSQL_USER') ?: 'root';
    if (!$socket || str_contains($socket, ';') || !$database || !preg_match('/\A[A-Za-z0-9_]+\z/', $database)) {
        throw new RuntimeException('Expected a MySQL socket path and database name.');
    }
    umask(0077);
    $directory = $argv[1];
    $db = new PDO("mysql:unix_socket=$socket;dbname=$database;charset=utf8mb4", $user, getenv('NEXTBUF_PHP_MYSQL_PASSWORD') ?: '', [
        PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION,
        PDO::ATTR_STRINGIFY_FETCHES => true,
    ]);
    $db->exec("SET time_zone = '+00:00'");
    $db->exec('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ');
    $db->exec('START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY');
    $tables = $db->query("SELECT TABLE_NAME, ENGINE FROM information_schema.TABLES
        WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME")->fetchAll(PDO::FETCH_ASSOC);
    $manifest = ['version' => 1, 'tables' => []];
    foreach ($tables as $table) {
        if ($table['ENGINE'] !== 'InnoDB') {
            throw new RuntimeException('The snapshot requires transactional source tables.');
        }
        $manifest['tables'][] = exportTable($db, $directory, $table['TABLE_NAME']);
    }
    $db->exec('COMMIT');
    $file = fopen($directory . '/manifest.json', 'xb');
    if ($file === false) {
        throw new RuntimeException('Cannot create the manifest.');
    }
    writeLine($file, jsonLine($manifest));
    fclose($file);
    printf("Exported %d tables.\n", count($manifest['tables']));
} catch (Throwable $error) {
    fwrite(STDERR, sprintf("PHP export failed at line %d (%s, code %s).\n", $error->getLine(), get_class($error), $error->getCode()));
    exit(1);
}
