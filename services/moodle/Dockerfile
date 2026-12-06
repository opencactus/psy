FROM composer:2 AS composer

FROM php:8.4-apache-trixie

ADD --chmod=0755 https://github.com/mlocati/docker-php-extension-installer/releases/latest/download/install-php-extensions /usr/local/bin/

# Moodle 5.3's routed REST API and Personal Access Token UI use the
# league/oauth2-server package. The upstream distribution includes
# composer.json/composer.lock but not the vendor tree, so install the locked
# production dependencies while building the image. Without this step Moodle
# fails with "ScopeRepositoryInterface not found" as soon as a PAT is created.
COPY --from=composer /usr/bin/composer /usr/local/bin/composer

# Use HTTPS for Debian repositories as well as GitHub/Moodle downloads. Fail on
# incomplete indexes instead of continuing with a misleading "package not found".
# Keep these settings in a file: install-php-extensions also invokes APT.
RUN set -eu; \
    for apt_source in /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do \
        if [ -f "$apt_source" ]; then \
            sed -i \
                -e 's|http://deb.debian.org|https://deb.debian.org|g' \
                -e 's|http://security.debian.org|https://security.debian.org|g' \
                "$apt_source"; \
        fi; \
    done; \
    printf '%s\n' \
        'Acquire::Retries "2";' \
        'Acquire::http::Timeout "20";' \
        'Acquire::https::Timeout "20";' \
        'APT::Update::Error-Mode "any";' \
        > /etc/apt/apt.conf.d/80network

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        unzip \
    && install-php-extensions intl pgsql pdo_pgsql zip gd opcache soap curl \
    && apt-get clean && rm -rf /var/lib/apt/lists/*

RUN echo "max_input_vars = 6000" > /usr/local/etc/php/conf.d/moodle.ini

RUN curl -Lf https://packaging.moodle.org/stable503/moodle-latest-503.tgz -o moodle.tgz \
    && tar -xzf moodle.tgz -C /var/www/html --strip-components=1 \
    && rm moodle.tgz \
    && COMPOSER_ALLOW_SUPERUSER=1 composer install \
        --no-dev --no-interaction --no-progress --prefer-dist \
        --classmap-authoritative --working-dir=/var/www/html \
    && chown -R www-data:www-data /var/www/html

COPY --chown=www-data:www-data local/psy_media /var/www/html/public/local/psy_media
COPY --chown=www-data:www-data mod/psyvideo /var/www/html/public/mod/psyvideo

RUN mkdir -p /var/www/moodledata \
    && chown -R www-data:www-data /var/www/moodledata \
    && chmod -R 755 /var/www/moodledata

RUN sed -i 's!/var/www/html!/var/www/html/public!g' /etc/apache2/sites-available/000-default.conf \
    && sed -i 's!/var/www/html!/var/www/html/public!g' /etc/apache2/sites-available/default-ssl.conf 2>/dev/null || true

COPY docker-entrypoint.sh /usr/local/bin/
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["apache2-foreground"]
