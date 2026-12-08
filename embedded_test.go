package di

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

type embeddedDependency struct{}

type embeddedRequestDependency struct {
	_ Scope `di.scope:"request"`
}

type EmbeddedBase struct {
	Dependency *embeddedDependency `di.inject:""`
}

type EmbeddedRequestBase struct {
	Request *embeddedRequestDependency `di.inject:"request"`
}

// An injection error inside an embedded struct must fail startup, exactly as
// it does for the bean's own fields, instead of leaving the field nil.
func TestEmbeddedInjectionErrorsFailInitialization(t *testing.T) {
	for _, test := range []struct {
		name     string
		beanType reflect.Type
		expected string
	}{
		{"missing dependency", reflect.TypeFor[*struct{ EmbeddedBase }](), "no candidates found for the injection"},
		{"request-scoped dependency", reflect.TypeFor[*struct{ EmbeddedRequestBase }](), requestScopedBeansCantBeInjected},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer resetContainer()
			_, err := RegisterBean("request", reflect.TypeFor[*embeddedRequestDependency]())
			require.NoError(t, err)
			_, err = RegisterBean("bean", test.beanType)
			require.NoError(t, err)
			require.EqualError(t, InitializeContainer(), test.expected)
		})
	}
}
